package mcptools

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// api answers homeport's API from a map of paths, and keeps what it was
// asked.
type api struct {
	answers map[string]string
	asked   []string
}

func (a *api) RoundTrip(r *http.Request) (*http.Response, error) {
	a.asked = append(a.asked, r.Method+" "+r.URL.Path)
	body, code := a.answers[r.URL.Path], 200
	if body == "" {
		body, code = `{"error":"not found"}`, 404
	}
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

const (
	who  = `{"user":{"id":"u1","email":"ada@acme.test"},"teams":[{"ID":"t1","Slug":"acme","Name":"Acme","Role":"owner"}]}`
	apps = `[{"ID":"a1","ProjectName":"shop","Environment":"production","Domain":"shop.homeport.run","Status":"running"},
		{"ID":"a2","ProjectName":"shop","Environment":"staging","Domain":"shop-staging.homeport.run","Status":"running"}]`
)

func session(t *testing.T, a *api) *mcp.ClientSession {
	t.Helper()
	s := mcp.NewServer(&mcp.Implementation{Name: "homeport", Version: "1"}, nil)
	AddOver(s, a)
	st, ct := mcp.NewInMemoryTransports()
	if _, err := s.Connect(context.Background(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "claude", Version: "1"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res.Content[0].(*mcp.TextContent).Text, res.IsError
}

// Every shared tool only looks: marked so, and asking the API with GETs
// alone.
func TestEverySharedToolOnlyLooks(t *testing.T) {
	p := "/v1/cli/teams/t1/apps/a1"
	a := &api{answers: map[string]string{
		"/v1/cli/whoami": who, "/v1/cli/teams/t1/apps": apps, "/v1/cli/teams/t1/usage": `{}`,
		p + "/deploys": `{"deploys":[]}`, "/v1/cli/teams/t1/builds/b1": `{"ID":"b1"}`, p + "/logs": `{}`, p + "/env": `{}`,
		p + "/database": `{}`, p + "/domains": `{}`, p + "/custom-domains": `{}`, p + "/domains/x.test": `{}`, p + "/queue": `{}`,
	}}
	cs := session(t, a)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		// a description says what the tool does: Anthropic's directory takes
		// none that say how to behave, or that send the model to another tool
		says := strings.ToLower(tool.Description)
		for _, other := range res.Tools {
			if strings.Contains(says, other.Name) && strings.Contains(other.Name, "_") {
				t.Errorf("%s's description names %s", tool.Name, other.Name)
			}
		}
		for _, not := range []string{"start here", "instruction"} {
			if strings.Contains(says, not) {
				t.Errorf("%s's description says %q", tool.Name, not)
			}
		}
		// OpenAI's directory wants all three said, false ones too
		if h := tool.Annotations; h == nil || h.DestructiveHint == nil || *h.DestructiveHint || h.OpenWorldHint == nil || *h.OpenWorldHint {
			t.Errorf("%s: safety labels %+v", tool.Name, h)
		}
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s isn't marked as only looking", tool.Name)
		}
		// what Claude and ChatGPT show people in the name's place
		if tool.Title == "" {
			t.Errorf("%s has no title", tool.Name)
		}
		args := map[string]any{"team": "acme", "app": "shop"}
		switch tool.Name {
		case "list_apps":
			args = nil
		case "usage":
			args = map[string]any{"team": "acme"}
		case "deploy_status":
			args = map[string]any{"team": "acme", "build": "b1"}
		case "get_domain":
			args["domain"] = "x.test"
		}
		if text, isErr := call(t, cs, tool.Name, args); isErr {
			t.Errorf("%s: %s", tool.Name, text)
		}
	}
	if len(res.Tools) != 10 {
		t.Errorf("%d tools", len(res.Tools))
	}
	for _, r := range a.asked {
		if !strings.HasPrefix(r, "GET ") {
			t.Errorf("a tool that only looks asked %s", r)
		}
	}
}

// Why a deploy failed is found from the app alone: its deploys, then the
// one that failed - by its build, or by itself when it had none.
func TestWhyADeployFailed(t *testing.T) {
	a := &api{answers: map[string]string{
		"/v1/cli/whoami": who, "/v1/cli/teams/t1/apps": apps,
		"/v1/cli/teams/t1/apps/a2/deploys": `{"deploys":[{"build":"b7","status":"failed","why":"npm run build failed","commit":"abc"},{"deploy":"d2","status":"failed","why":"it didn't answer","commit":"def"}]}`,
		"/v1/cli/teams/t1/builds/b7":       `{"ID":"b7","Status":"failed","Reason":"npm run build failed","Log":"error TS2304"}`,
		"/v1/cli/teams/t1/deploys/d2":      `{"ID":"d2","Status":"failed","Detail":"it didn't answer","Hint":"listen on PORT"}`,
	}}
	cs := session(t, a)
	text, isErr := call(t, cs, "list_deploys", map[string]any{"team": "acme", "app": "shop", "environment": "staging"})
	if isErr || !strings.Contains(text, `"b7"`) || !strings.Contains(text, `"d2"`) || !strings.Contains(text, "npm run build failed") {
		t.Fatalf("%v %s", isErr, text)
	}
	if text, isErr := call(t, cs, "deploy_status", map[string]any{"team": "acme", "build": "b7"}); isErr || !strings.Contains(text, "error TS2304") {
		t.Fatalf("%v %s", isErr, text)
	}
	if text, isErr := call(t, cs, "deploy_status", map[string]any{"team": "acme", "deploy": "d2"}); isErr || !strings.Contains(text, "listen on PORT") {
		t.Fatalf("%v %s", isErr, text)
	}
	for _, args := range []map[string]any{{"team": "acme"}, {"team": "acme", "build": "b7", "deploy": "d2"}} {
		if text, isErr := call(t, cs, "deploy_status", args); !isErr || !strings.Contains(text, "one of them") {
			t.Fatalf("%v: %v %s", args, isErr, text)
		}
	}
}

// An app's own domains are listed beside its tenants'.
func TestAnAppsOwnDomainsAreListed(t *testing.T) {
	a := &api{answers: map[string]string{
		"/v1/cli/whoami": who, "/v1/cli/teams/t1/apps": apps,
		"/v1/cli/teams/t1/apps/a1/custom-domains": `{"domains":[{"domain":"acme.com","status":"live"}]}`,
		"/v1/cli/teams/t1/apps/a1/domains":        `{"domains":[{"domain":"tenant.test","status":"pending"}],"total":1}`,
	}}
	text, isErr := call(t, session(t, a), "list_domains", map[string]any{"team": "acme", "app": "shop"})
	if isErr || !strings.Contains(text, "acme.com") || !strings.Contains(text, "tenant.test") {
		t.Fatalf("%v %s", isErr, text)
	}
}

// Over homeport's own address there's no folder to say which app: it's
// named, or refused, never guessed.
func TestAnAppIsNamedNeverGuessed(t *testing.T) {
	a := &api{answers: map[string]string{"/v1/cli/whoami": who, "/v1/cli/teams/t1/apps": apps}}
	cs := session(t, a)
	for _, args := range []map[string]any{{}, {"team": "acme"}, {"app": "shop"}, {"team": "other", "app": "shop"}, {"team": "acme", "app": "nope"}, {"team": "acme", "app": "shop", "environment": "nope"}} {
		if text, isErr := call(t, cs, "runtime_logs", args); !isErr {
			t.Errorf("%v: %s", args, text)
		}
	}
	if slices.ContainsFunc(a.asked, func(r string) bool { return strings.HasSuffix(r, "/logs") }) {
		t.Errorf("read logs of an app nobody named: %v", a.asked)
	}
}

// Checking one finds it whichever kind it is: the app's own, or a tenant's.
func TestADomainOfEitherKindIsChecked(t *testing.T) {
	const p = "/v1/cli/teams/t1/apps/a1"
	a := &api{answers: map[string]string{
		"/v1/cli/whoami": who, "/v1/cli/teams/t1/apps": apps,
		p + "/custom-domains":      `{"domains":[{"domain":"acme.com","status":"live"}]}`,
		p + "/domains/tenant.test": `{"domain":"tenant.test","status":"pending"}`,
	}}
	cs := session(t, a)
	for domain, want := range map[string]string{"Acme.com": `"status": "live"`, "tenant.test": `"status": "pending"`} {
		if text, isErr := call(t, cs, "get_domain", map[string]any{"team": "acme", "app": "shop", "domain": domain}); isErr || !strings.Contains(text, want) {
			t.Errorf("%s: %v %s", domain, isErr, text)
		}
	}
	if text, isErr := call(t, cs, "get_domain", map[string]any{"team": "acme", "app": "shop", "domain": "nobodys.test"}); !isErr {
		t.Errorf("one it doesn't have: %s", text)
	}
}
