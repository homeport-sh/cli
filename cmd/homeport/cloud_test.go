package main

import (
	"archive/tar"
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/homeport-sh/cli/envfile"
	"github.com/homeport-sh/cli/internal/cloud"
	"github.com/homeport-sh/cli/internal/config"
)

const (
	team1   = "7e000000-0000-4000-8000-000000000001"
	blogID  = "a0000000-0000-4000-8000-000000000001"
	stageID = "a0000000-0000-4000-8000-000000000002"
	apiID   = "a0000000-0000-4000-8000-000000000003"
)

// fakeAPI is homeport.sh's API as the CLI sees it.
type fakeAPI struct {
	t   *testing.T
	srv *httptest.Server
	mu  sync.Mutex

	// noPrivate: an API that doesn't know of private apps
	noPrivate bool

	// signing in: polls answered pending first, then slow_down once, then
	// how it ends ("approve", "deny", "expire")
	pending int
	slow    bool
	ending  string
	issued  []string // tokens given
	revoked []string // tokens logged out

	apps     []cloud.App
	uploads  map[string][]byte
	deploys  []cloud.DeployRequest
	refuse   *cloud.Error // the deploy's answer, when it's refused
	tails    []string     // a build's log as each poll sees it
	build    string       // how it ends: succeeded, failed
	reason   string
	steps    []string // the deploy's statuses, poll by poll
	detail   string
	hint     string
	buildGet int

	tokenNames []string          // tokens made for CI, by name
	tokenFor   []string          // and the team/app each is for, by id
	env        map[string]string // an environment's variables, as set
	files      map[string][]byte // its file variables, as set
	envApp     string            // the environment the last set was for
	envPosts   int               // how many sets reached the platform
	// delivery is where the values stand on the host, each read of the env
	// the next (the last kept); none, a platform before it
	delivery      []map[string]any
	available     map[string]string         // who sees each variable, by name, as the platform holds it
	availSent     map[string]string         // the availability the last set sent
	rolesSent     map[string]fakeRoleChange // the values for one role the last set sent
	setSent       map[string]string         // the values the last set sent
	secret        map[string]bool           // which values are secrets, by name, as the platform holds it (unsaid: a secret)
	secretSent    map[string]bool           // the kinds the last set sent
	roles         map[string][]string       // the roles with a value of their own, by name
	rolesOnly     map[string]bool           // names with no value for all
	refs          map[string][]string       // the variables each value names, by name (a secret's too)
	resolved      map[string]string         // each variable's value naming others, resolved, by name
	homeport      map[string]string         // what homeport set, by name: why
	rebuilds      int                       // env rebuilds asked for
	builtChanged  map[string]bool           // names whose change a build sees since the last rebuild
	noLive        bool                      // nothing live to rebuild
	dbCalls       []string
	pulled        []string // the apps whose add-on credentials were pulled
	pullValues    map[string]string
	withheld      []string
	created       []fakeCreate         // apps made (POST /v1/cli/teams/{team}/apps)
	domains       []cloud.Domain       // an app's platform domains, by name
	customDomains []cloud.CustomDomain // an app's own domains
	domainCalls   []string             // each Domains API call: method, app and what follows /domains
	noWWW         []bool               // each add's no_www
	proxyCalls    []string             // each proxy switch: method, domain and on
	queue         *cloud.Queue         // an app's queue (nil: it has none)
	queueBusy     bool                 // a drain is running: Drain now is refused
	queueCalls    []string             // each Queue API call: method and what follows /queue
	runs          []cloud.CommandRun   // a command run's reads, one a read (the last one stays); nil: none runs
	runVia        []string             // each runs API call's Homeport-Via
	runRefuse     *cloud.Error         // a run's start, when it's refused
	runCalls      []string             // each runs API call: method, what follows /runs and the body's command
	logPages      []cloud.Logs         // runtime logs, read by read (nil: one line, panic: boom)
	logReads      []string             // each logs read: the app and the cursor it sent
	logRefuse     *cloud.Error         // a logs read's answer, when it's refused
	audit         []map[string]any     // the team's activity, newest first, as the API gives each entry
	auditDays     int                  // how far back the plan keeps (0: 30)
	auditPage     int                  // the most entries a page answers (0: as many as asked)
	auditReads    []url.Values         // each activity read's query
	auditExports  []url.Values         // each export's query
	auditNote     string               // an export cut short: its Homeport-Export-Note
	rollbacks     []struct {
		Deploy     string `json:"deploy"`
		RunRelease bool   `json:"run_release"`
	}
}

// fakeCreate is what an app was made with.
type fakeCreate struct {
	Name        string `json:"name"`
	Environment string `json:"environment"`
	Root        string `json:"root"`
	Private     bool   `json:"private"`
}

type fakeRoleChange struct {
	Set    map[string]string
	Unset  []string
	Secret map[string]bool
}

func newFakeAPI(t *testing.T) *fakeAPI {
	f := &fakeAPI{t: t, ending: "approve", uploads: map[string][]byte{}, build: "succeeded",
		apps: []cloud.App{
			{ID: blogID, Name: "blog", ProjectName: "blog", Environment: "production", Builds: "hosted", Domain: "blog.homeport.app"},
			{ID: stageID, Name: "blog-staging", ProjectName: "blog", Environment: "staging", Builds: "hosted", Domain: "blog-staging.homeport.app"},
			{ID: apiID, Name: "api", ProjectName: "api", Environment: "production", Builds: "ci", Domain: "api.homeport.app"},
		},
		tails: []string{"==> fetching\n", "==> fetching\ncompiling\n", "==> fetching\ncompiling\n==> built\n"},
		steps: []string{"uploaded", "deploying", "live"}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPI) write(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func (f *fakeAPI) signedIn(r *http.Request) bool {
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	for _, r := range f.revoked {
		if r == tok {
			return false
		}
	}
	for _, i := range f.issued {
		if i == tok {
			return true
		}
	}
	return tok == "hpcli_from-ci"
}

func (f *fakeAPI) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := r.URL.Path
	switch {
	case r.Method == "POST" && p == "/v1/cli/device":
		var in struct{ Name string }
		json.NewDecoder(r.Body).Decode(&in)
		if in.Name != "alice-laptop" {
			f.t.Errorf("device named %q", in.Name)
		}
		f.write(w, 200, map[string]any{"device_code": "dev-code", "user_code": "BCDF-GHJK",
			"verification_uri": "https://app.homeport.test/cli", "verification_uri_complete": "https://app.homeport.test/cli?code=BCDF-GHJK",
			"expires_in": 600, "interval": 5})
		return
	case r.Method == "POST" && p == "/v1/cli/device/token":
		switch {
		case f.pending > 0:
			f.pending--
			f.write(w, 400, map[string]string{"error": cloud.Pending})
		case f.slow:
			f.slow = false
			f.write(w, 400, map[string]string{"error": cloud.SlowDown})
		case f.ending == "deny":
			f.write(w, 400, map[string]string{"error": cloud.Denied})
		case f.ending == "expire":
			f.write(w, 400, map[string]string{"error": cloud.Expired})
		default:
			// each API's tokens its own
			tok := "hpcli_secret" + strings.Repeat("x", len(f.issued)) + "-" + f.srv.URL[strings.LastIndex(f.srv.URL, ":")+1:]
			f.issued = append(f.issued, tok)
			f.write(w, 200, map[string]any{"token": tok, "token_id": "t1", "name": "alice-laptop",
				"expires_at": time.Now().Add(90 * 24 * time.Hour), "user": map[string]string{"name": "Alice Doe", "email": "alice@example.com", "login": "alice"}})
		}
		return
	case r.Method == "PUT" && strings.HasPrefix(p, "/bucket/"):
		if r.Header.Get("Authorization") != "" {
			f.t.Error("the token went to the bucket")
		}
		b, _ := io.ReadAll(r.Body)
		if int64(len(b)) != r.ContentLength {
			f.t.Errorf("PUT %d bytes, said %d", len(b), r.ContentLength)
		}
		f.uploads[strings.TrimPrefix(p, "/bucket/")] = b
		return
	}
	if !f.signedIn(r) {
		f.write(w, 401, map[string]string{"error": "not signed in"})
		return
	}
	switch {
	case r.Method == "GET" && p == "/v1/cli/whoami":
		f.write(w, 200, map[string]any{"user": map[string]string{"name": "Alice Doe", "email": "alice@example.com", "login": "alice"},
			"token":     map[string]any{"id": "t1", "name": "alice-laptop", "created_at": time.Now(), "expires_at": time.Now().Add(90 * 24 * time.Hour)},
			"teams":     []map[string]string{{"ID": team1, "Name": "alice", "Slug": "alice", "Role": "owner"}},
			"dashboard": "https://app.homeport.test"})
	case r.Method == "GET" && strings.HasSuffix(p, "/env/addons"):
		app := strings.TrimSuffix(strings.TrimPrefix(p, "/v1/cli/teams/"+team1+"/apps/"), "/env/addons")
		f.pulled = append(f.pulled, app)
		if app == blogID || app == apiID { // production's
			f.write(w, 400, map[string]string{"error": "production's credentials aren't pulled to a laptop", "field": "environment"})
			return
		}
		values := f.pullValues
		if values == nil {
			values = map[string]string{"DATABASE_URL": "postgres://u:pw@db/x", "AWS_ACCESS_KEY_ID": "AKIA1"}
		}
		f.write(w, 200, map[string]any{"Values": values, "Withheld": f.withheld})
	case r.Method == "POST" && p == "/v1/cli/tokens":
		var in struct{ Name, Team, App string }
		json.NewDecoder(r.Body).Decode(&in)
		f.tokenNames = append(f.tokenNames, in.Name)
		f.tokenFor = append(f.tokenFor, in.Team+"/"+in.App)
		f.write(w, 200, map[string]any{"Token": "hpcli_ci-token", "Session": map[string]any{"ID": "c9", "Name": in.Name}})
	case r.Method == "DELETE" && p == "/v1/cli/token":
		f.revoked = append(f.revoked, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		w.WriteHeader(204)
	case r.Method == "GET" && p == "/v1/cli/teams/"+team1+"/apps":
		f.write(w, 200, f.apps)
	case r.Method == "POST" && p == "/v1/cli/teams/"+team1+"/apps":
		var in fakeCreate
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			f.write(w, 400, map[string]string{"error": err.Error()})
			return
		}
		for _, a := range f.apps {
			if a.ProjectName == in.Name {
				f.write(w, 400, map[string]string{"error": "the team already has an app called " + in.Name, "field": "name"})
				return
			}
		}
		f.created = append(f.created, in)
		made := cloud.App{ID: fmt.Sprintf("a0000000-0000-4000-8000-1%011d", len(f.created)), Name: in.Name, ProjectName: in.Name,
			Environment: cmp.Or(in.Environment, "production"), Builds: "hosted", Domain: in.Name + ".homeport.app", Status: "no deploys yet",
			Private: in.Private && !f.noPrivate}
		f.apps = append(f.apps, made)
		f.write(w, 201, made)
	case r.Method == "GET" && strings.HasPrefix(p, "/v1/cli/teams/"+team1+"/apps/") && !strings.Contains(strings.TrimPrefix(p, "/v1/cli/teams/"+team1+"/apps/"), "/"):
		for _, a := range f.apps {
			if a.ID == strings.TrimPrefix(p, "/v1/cli/teams/"+team1+"/apps/") {
				f.write(w, 200, a)
				return
			}
		}
		f.write(w, 404, map[string]string{"error": "not found"})
	case r.Method == "POST" && strings.HasSuffix(p, "/sources"):
		var in struct{ Bytes int64 }
		json.NewDecoder(r.Body).Decode(&in)
		f.write(w, 200, map[string]any{"ID": "s1", "URL": f.srv.URL + "/bucket/s1", "MaxBytes": 500 << 20})
	case r.Method == "POST" && strings.HasSuffix(p, "/deploys"):
		var in cloud.DeployRequest
		json.NewDecoder(r.Body).Decode(&in)
		f.deploys = append(f.deploys, in)
		if f.refuse != nil {
			f.write(w, f.refuse.Status, map[string]string{"error": f.refuse.Message, "field": f.refuse.Field})
			return
		}
		f.write(w, 200, map[string]string{"build": "b1"})
	case r.Method == "GET" && p == "/v1/cli/teams/"+team1+"/builds/b1":
		i := min(f.buildGet, len(f.tails)-1)
		f.buildGet++
		status, deploy := "running", ""
		if f.buildGet >= len(f.tails) {
			status = f.build
			if status == "succeeded" {
				deploy = "d1"
			}
		}
		f.write(w, 200, map[string]any{"ID": "b1", "Status": status, "Reason": f.reason, "Deploy": deploy, "Log": f.tails[i]})
	case strings.HasSuffix(p, "/env") && r.Method == "GET":
		names := slices.Sorted(maps.Keys(f.env))
		files := []map[string]any{}
		for _, n := range slices.Sorted(maps.Keys(f.files)) {
			names = append(names, n)
			files = append(files, map[string]any{"Name": n, "Meta": envfile.Inspect(f.files[n])})
		}
		slices.Sort(names)
		vars := []map[string]any{}
		needs := false
		for _, n := range names {
			a := f.available[n]
			if a == "" {
				a = "runtime"
			}
			src, why := "own", ""
			if w, ok := f.homeport[n]; ok {
				src, why = "homeport", w
			}
			v := map[string]any{"Name": n, "Available": a, "Source": src, "Why": why, "Secret": true}
			if s, ok := f.secret[n]; ok && !s {
				v["Secret"], v["Value"] = false, f.env[n]
			}
			if r := f.roles[n]; len(r) > 0 {
				v["Roles"] = r
			}
			if f.rolesOnly[n] {
				v["RolesOnly"] = true
			}
			if r := f.refs[n]; len(r) > 0 {
				v["Refs"] = r
			}
			if r, ok := f.resolved[n]; ok {
				v["Resolved"] = r
			}
			vars = append(vars, v)
			needs = needs || f.builtChanged[n]
		}
		out := map[string]any{"Names": names, "Files": files, "Vars": vars, "NeedsRebuild": needs}
		if len(f.delivery) > 0 {
			out["Delivery"] = f.delivery[0]
			if len(f.delivery) > 1 {
				f.delivery = f.delivery[1:]
			}
		}
		f.write(w, 200, out)
	case strings.HasSuffix(p, "/rebuild") && r.Method == "POST":
		if f.noLive {
			f.write(w, 400, map[string]any{"Error": "nothing is live to rebuild: deploy first"})
			return
		}
		f.rebuilds++
		f.builtChanged = nil
		f.write(w, 200, map[string]any{"build": "b9"})
	case strings.HasSuffix(p, "/env") && r.Method == "POST":
		var in struct {
			Set       map[string]string
			Files     map[string][]byte
			Unset     []string
			Available map[string]string
			Roles     map[string]fakeRoleChange
			Secret    map[string]bool
		}
		json.NewDecoder(r.Body).Decode(&in)
		f.envPosts++
		f.setSent, f.secretSent = in.Set, in.Secret
		if f.secret == nil {
			f.secret = map[string]bool{}
		}
		for k, s := range in.Secret {
			was, known := f.secret[k]
			if _, set := in.Set[k]; !set && !s && (!known || was) {
				f.write(w, 400, map[string]any{"Error": k + " is a secret: its value is never shown. Rotate it to make it a variable."})
				return
			}
			f.secret[k] = s
		}
		f.availSent = in.Available
		f.rolesSent = in.Roles
		if f.available == nil {
			f.available = map[string]string{}
		}
		if f.builtChanged == nil {
			f.builtChanged = map[string]bool{}
		}
		for k := range in.Set {
			if _, had := f.available[k]; !had {
				f.available[k] = string(envfile.DefaultAvailable(k))
			}
		}
		for k, a := range in.Available {
			if f.available[k] != "runtime" || a != "runtime" {
				f.builtChanged[k] = true
			}
			f.available[k] = a
		}
		for k := range in.Set {
			if f.available[k] != "runtime" {
				f.builtChanged[k] = true
			}
		}
		f.envApp = strings.TrimSuffix(strings.TrimPrefix(p, "/v1/cli/teams/"+team1+"/apps/"), "/env")
		if f.env == nil {
			f.env = map[string]string{}
		}
		if f.files == nil {
			f.files = map[string][]byte{}
		}
		for k, v := range in.Set {
			f.env[k] = v
			delete(f.files, k)
		}
		for k, v := range in.Files {
			f.files[k] = v
			delete(f.env, k)
		}
		for _, k := range in.Unset {
			delete(f.env, k)
			delete(f.files, k)
		}
		names := slices.Sorted(maps.Keys(f.env))
		names = append(names, slices.Collect(maps.Keys(f.files))...)
		slices.Sort(names)
		f.write(w, 200, names)
	case strings.Contains(p, "/queue"):
		f.serveQueue(w, r)
	case strings.Contains(p, "/runs"):
		f.serveRuns(w, r)
	case strings.HasSuffix(p, "/logs"):
		f.serveLogs(w, r)
	case r.Method == "GET" && p == "/v1/cli/teams/"+team1+"/audit":
		f.serveAudit(w, r)
	case r.Method == "GET" && p == "/v1/cli/teams/"+team1+"/audit/export":
		f.serveAuditExport(w, r)
	case strings.Contains(p, "/custom-domains/") && strings.HasSuffix(p, "/proxy"):
		f.serveProxy(w, r)
	case strings.HasSuffix(p, "/custom-domains"):
		f.write(w, 200, map[string]any{"domains": append([]cloud.CustomDomain{}, f.customDomains...)})
	case strings.Contains(p, "/domains"):
		f.serveDomains(w, r)
	case strings.Contains(p, "/database"):
		f.dbCalls = append(f.dbCalls, r.Method+" "+p[strings.Index(p, "/database"):])
		f.write(w, 200, map[string]any{"Available": true, "Database": nil,
			"Attachable": []map[string]any{{"ID": "db2", "Name": "api-production", "UsedBy": []string{"api-production"}}}})
	case strings.HasSuffix(p, "/usage"):
		f.write(w, 200, map[string]any{"Plan": "Starter", "Estimate": map[string]any{"TotalCents": 900}})
	case strings.HasSuffix(p, "/rollback") && r.Method == "POST":
		var in struct {
			Deploy     string `json:"deploy"`
			RunRelease bool   `json:"run_release"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		f.rollbacks = append(f.rollbacks, in)
		f.write(w, 200, map[string]string{"deploy": "d1"})
	case r.Method == "GET" && p == "/v1/cli/teams/"+team1+"/deploys/d1":
		s := f.steps[0]
		if len(f.steps) > 1 {
			f.steps = f.steps[1:]
		}
		f.write(w, 200, map[string]any{"ID": "d1", "Status": s, "Detail": f.detail, "Hint": f.hint})
	default:
		f.t.Errorf("unexpected %s %s", r.Method, p)
		w.WriteHeader(404)
	}
}

// serveQueue is an app's queue: its status, a drain started now, its
// failed jobs retried.
func (f *fakeAPI) serveQueue(w http.ResponseWriter, r *http.Request) {
	_, rest, _ := strings.Cut(r.URL.Path, "/queue")
	f.queueCalls = append(f.queueCalls, r.Method+" "+rest)
	switch {
	case f.queue == nil:
		f.write(w, 404, map[string]string{"error": "blog has no queue: deploy it with one"})
	case r.Method == "GET" && rest == "":
		f.write(w, 200, f.queue)
	case r.Method == "POST" && rest == "/drain" && f.queueBusy:
		f.write(w, 409, map[string]string{"error": "a drain is running: it works what's queued"})
	case r.Method == "POST" && (rest == "/drain" || rest == "/retry-failed"):
		f.write(w, 202, map[string]string{"id": "qd1", "status": "queued"})
	default:
		f.t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		w.WriteHeader(404)
	}
}

// serveRuns is an app's one-off commands: one started, then its reads.
func (f *fakeAPI) serveRuns(w http.ResponseWriter, r *http.Request) {
	_, rest, _ := strings.Cut(r.URL.Path, "/runs")
	var in struct {
		Command string `json:"command"`
		Timeout int    `json:"timeout_seconds"`
	}
	f.runVia = append(f.runVia, r.Header.Get("Homeport-Via"))
	if r.Method == "POST" {
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.runCalls = append(f.runCalls, fmt.Sprintf("POST %s %d", in.Command, in.Timeout))
	} else {
		f.runCalls = append(f.runCalls, r.Method+" "+rest+"?"+r.URL.RawQuery)
	}
	switch {
	case r.Method == "POST" && f.runRefuse != nil:
		f.write(w, f.runRefuse.Status, map[string]string{"error": f.runRefuse.Message})
	case r.Method == "POST" && rest == "":
		f.write(w, 201, cloud.CommandRun{ID: "cr1", Command: in.Command, Status: "running", TimeoutSeconds: 600})
	case r.Method == "GET" && rest == "" && len(f.runs) > 0:
		f.write(w, 200, map[string]any{"runs": []cloud.CommandRun{{ID: "cr1", Command: "artisan migrate", Status: f.runs[0].Status}}})
	case r.Method == "GET" && rest == "/cr1" && len(f.runs) > 0:
		read := f.runs[0]
		if len(f.runs) > 1 {
			f.runs = f.runs[1:]
		}
		f.write(w, 200, read)
	default:
		f.t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		w.WriteHeader(404)
	}
}

// serveLogs is an environment's runtime logs: logPages, a page a read,
// then nothing new (the cursor sent back).
func (f *fakeAPI) serveLogs(w http.ResponseWriter, r *http.Request) {
	app := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/cli/teams/"+team1+"/apps/"), "/logs")
	cursor := r.URL.Query().Get("cursor")
	f.logReads = append(f.logReads, app+" "+cursor)
	switch {
	case f.logRefuse != nil:
		f.write(w, f.logRefuse.Status, map[string]string{"error": f.logRefuse.Message})
	case f.logPages == nil:
		f.write(w, 200, map[string]any{"Cursor": "c2", "Lines": []map[string]any{{"Time": "2026-10-08T12:00:00Z", "Level": "error", "Message": "panic: boom", "Process": "web"}}})
	case len(f.logReads) <= len(f.logPages):
		f.write(w, 200, f.logPages[len(f.logReads)-1])
	default:
		f.write(w, 200, cloud.Logs{Cursor: cursor, Lines: []cloud.LogLine{}})
	}
}

// serveProxy is a custom domain's proxy switch: the link for a live one
// not that way already, as the API refuses the rest.
func (f *fakeAPI) serveProxy(w http.ResponseWriter, r *http.Request) {
	_, rest, _ := strings.Cut(r.URL.EscapedPath(), "/custom-domains/")
	name, _ := url.PathUnescape(strings.TrimSuffix(rest, "/proxy"))
	var in struct {
		On bool `json:"on"`
	}
	json.NewDecoder(r.Body).Decode(&in)
	f.proxyCalls = append(f.proxyCalls, fmt.Sprintf("%s %s on=%v", r.Method, name, in.On))
	i := slices.IndexFunc(f.customDomains, func(d cloud.CustomDomain) bool { return d.Domain == name })
	switch {
	case i < 0:
		f.write(w, 404, map[string]string{"error": "not found"})
	case f.customDomains[i].Status != "live":
		f.write(w, 400, map[string]string{"error": "only a live domain's proxy can be switched", "field": "domain"})
	case in.On == f.customDomains[i].Proxied && in.On:
		f.write(w, 400, map[string]string{"error": "it's behind its DNS provider's proxy already", "field": "domain"})
	case in.On == f.customDomains[i].Proxied:
		f.write(w, 400, map[string]string{"error": "it isn't behind its DNS provider's proxy", "field": "domain"})
	default:
		f.write(w, 200, map[string]string{"url": "https://dc.example/v2/domainTemplates/providers/homeport.sh/services/subdomain-proxied/apply?domain=example.com&host=blog"})
	}
}

// serveDomains is the Domains API: two to a page, by name.
func (f *fakeAPI) serveDomains(w http.ResponseWriter, r *http.Request) {
	app, rest, _ := strings.Cut(strings.TrimPrefix(r.URL.EscapedPath(), "/v1/cli/teams/"+team1+"/apps/"), "/domains")
	f.domainCalls = append(f.domainCalls, r.Method+" "+app+" "+rest+r.URL.Query().Get("after"))
	name, connect := strings.CutSuffix(rest, "/connect")
	name, _ = url.PathUnescape(strings.TrimPrefix(name, "/"))
	i := slices.IndexFunc(f.domains, func(d cloud.Domain) bool { return d.Domain == name })
	switch {
	case r.Method == "GET" && rest == "":
		after := r.URL.Query().Get("after")
		page := cloud.Domains{Domains: []cloud.Domain{}, Total: len(f.domains), Included: 100}
		for _, d := range f.domains {
			if d.Status == "live" {
				page.Live++
			}
			if d.Domain <= after {
				continue
			}
			if len(page.Domains) == 2 {
				page.Next = page.Domains[1].Domain
				break
			}
			page.Domains = append(page.Domains, d)
		}
		f.write(w, 200, page)
	case r.Method == "POST" && rest == "":
		var in struct {
			Domain string `json:"domain"`
			NoWWW  bool   `json:"no_www"`
		}
		json.NewDecoder(r.Body).Decode(&in)
		f.noWWW = append(f.noWWW, in.NoWWW)
		if !strings.Contains(in.Domain, ".") {
			f.write(w, 400, map[string]string{"error": "that isn't a domain", "field": "domain"})
			return
		}
		d := cloud.Domain{Domain: in.Domain, Status: "pending", Why: "waiting for its DNS records", CreatedAt: "2026-10-22T12:00:00Z", DropsAt: "2026-10-29T12:00:00Z",
			Records: []cloud.DNSRecord{{Type: "CNAME", Name: "shop", FullName: in.Domain, Value: "blog.homeport.app"},
				{Type: "TXT", Name: "_homeport.shop", FullName: "_homeport." + in.Domain, Value: "homeport-verify=abc123"}}}
		f.domains = append(f.domains, d)
		// a root's www. (a www.'s root) comes with it, redirecting to it
		other := "www." + in.Domain
		if root, ok := strings.CutPrefix(in.Domain, "www."); ok {
			other = root
		}
		if strings.Count(strings.TrimPrefix(in.Domain, "www."), ".") == 1 && !in.NoWWW {
			c := cloud.Domain{Domain: other, Status: "pending", RedirectTo: in.Domain, CreatedAt: d.CreatedAt, Records: []cloud.DNSRecord{}}
			f.domains = append(f.domains, c)
			d.Companion = &c
		}
		slices.SortFunc(f.domains, func(a, b cloud.Domain) int { return strings.Compare(a.Domain, b.Domain) })
		f.write(w, 201, d)
	case i < 0:
		f.write(w, 404, map[string]string{"error": "no such domain"})
	case connect && r.Method == "POST" && (f.domains[i].Connect == nil || !f.domains[i].Connect.Available):
		f.write(w, 409, map[string]string{"error": "its DNS provider can't set its records itself"})
	case connect && r.Method == "POST":
		f.write(w, 200, map[string]string{"url": "https://dc.example/v2/domainTemplates/providers/homeport.sh?domain=" + name})
	case r.Method == "GET":
		f.write(w, 200, f.domains[i])
	case r.Method == "DELETE":
		f.domains = slices.Delete(f.domains, i, i+1)
		w.WriteHeader(204)
	}
}

// harness is the CLI run as a person would, against f.
type harness struct {
	f        *fakeAPI
	a        *app
	out, err *bytes.Buffer
	opened   []string
	slept    []time.Duration
}

func newHarness(t *testing.T, f *fakeAPI) *harness {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOMEPORT_API", f.srv.URL)
	t.Setenv("HOMEPORT_TOKEN", "")
	h := &harness{f: f, out: &bytes.Buffer{}, err: &bytes.Buffer{}}
	h.a = &app{in: strings.NewReader(""), out: h.out, err: h.err, wd: t.TempDir(),
		open:     func(u string) error { h.opened = append(h.opened, u); return nil },
		sleep:    func(_ context.Context, d time.Duration) error { h.slept = append(h.slept, d); return nil },
		hostname: func() (string, error) { return "alice-laptop", nil }}
	return h
}

func (h *harness) run(args ...string) int {
	h.out.Reset()
	h.err.Reset()
	return h.a.run(args)
}

func (h *harness) said() string { return h.out.String() + h.err.String() }

func (h *harness) login(t *testing.T) {
	t.Helper()
	if code := h.run("login"); code != 0 {
		t.Fatalf("login: %d %s", code, h.said())
	}
}

func TestLoginSignsInAndNeverShowsTheToken(t *testing.T) {
	f := newFakeAPI(t)
	f.pending, f.slow = 1, true
	h := newHarness(t, f)
	h.a.tty = true
	h.login(t)
	said := h.said()
	for _, want := range []string{"BCDF-GHJK", "https://app.homeport.test/cli?code=BCDF-GHJK", "Signed in as Alice Doe (alice@example.com)"} {
		if !strings.Contains(said, want) {
			t.Errorf("didn't say %q:\n%s", want, said)
		}
	}
	if strings.Contains(said, "hpcli_") {
		t.Fatal("printed the token")
	}
	if len(h.opened) != 1 || h.opened[0] != "https://app.homeport.test/cli?code=BCDF-GHJK" {
		t.Fatalf("opened %v", h.opened)
	}
	// polled at the interval, and slower once told to
	if len(h.slept) != 3 || h.slept[0] != 5*time.Second || h.slept[2] != 10*time.Second {
		t.Fatalf("slept %v", h.slept)
	}
	c, err := config.LoadCredentials()
	if err != nil || c.Token != f.issued[0] || c.Email != "alice@example.com" || c.Name != "alice-laptop" || c.API != f.srv.URL {
		t.Fatalf("credentials %+v %v", c, err)
	}
	if info, _ := os.Stat(config.CredentialsPath()); info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", info.Mode())
	}
}

func TestWithoutATerminalLoginOpensNoBrowser(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	h.login(t)
	if len(h.opened) != 0 || !strings.Contains(h.said(), "https://app.homeport.test/cli?code=BCDF-GHJK") {
		t.Fatalf("opened %v; said %s", h.opened, h.said())
	}
}

func TestLoggingInAgainRevokesTheOldSignIn(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	h.login(t)
	h.login(t)
	if len(f.revoked) != 1 || f.revoked[0] != f.issued[0] {
		t.Fatalf("revoked %v of %v", f.revoked, f.issued)
	}
	if c, _ := config.LoadCredentials(); c.Token != f.issued[1] {
		t.Fatal("kept the old token")
	}
}

func TestADeniedOrExpiredLoginSaysSo(t *testing.T) {
	for ending, want := range map[string]string{"deny": "denied", "expire": "expired"} {
		f := newFakeAPI(t)
		f.ending = ending
		h := newHarness(t, f)
		if code := h.run("login"); code != exitError || !strings.Contains(h.err.String(), want) {
			t.Errorf("%s: %d %s", ending, code, h.said())
		}
		if _, err := config.LoadCredentials(); err == nil {
			t.Errorf("%s: saved a sign-in", ending)
		}
	}
}

func TestWhoamiAndLogout(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	if code := h.run("whoami"); code != exitSignedOut || !strings.Contains(h.err.String(), "homeport login") {
		t.Fatalf("signed out: %d %s", code, h.said())
	}
	h.login(t)
	if code := h.run("whoami"); code != 0 {
		t.Fatalf("whoami: %d %s", code, h.said())
	}
	for _, want := range []string{"Alice Doe", "alice@example.com", "alice-laptop", "alice (owner)"} {
		if !strings.Contains(h.out.String(), want) {
			t.Errorf("whoami didn't say %q: %s", want, h.out.String())
		}
	}
	if code := h.run("logout"); code != 0 {
		t.Fatalf("logout: %d %s", code, h.said())
	}
	if len(f.revoked) != 1 || f.revoked[0] != f.issued[0] {
		t.Fatalf("not revoked on the server: %v", f.revoked)
	}
	if _, err := os.Stat(config.CredentialsPath()); !os.IsNotExist(err) {
		t.Fatal("the credentials are still there")
	}
	if code := h.run("logout"); code != 0 || !strings.Contains(h.said(), "not signed in") {
		t.Fatalf("logout twice: %d %s", code, h.said())
	}
}

// In CI there's no browser: HOMEPORT_TOKEN is the sign-in.
func TestATokenFromTheEnvironment(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	t.Setenv("HOMEPORT_TOKEN", "hpcli_from-ci")
	if code := h.run("whoami"); code != 0 {
		t.Fatalf("%d %s", code, h.said())
	}
}

func TestLinkingWithFlags(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	h.login(t)
	if code := h.run("link", "--team", "alice", "--app", "blog", "--env", "staging"); code != 0 {
		t.Fatalf("%d %s", code, h.said())
	}
	l, at, err := config.FindLink(h.a.wd)
	if err != nil || at != h.a.wd || *l != (config.Link{Team: team1, TeamSlug: "alice", App: stageID, Project: "blog", Environment: "staging"}) {
		t.Fatalf("%+v %v", l, err)
	}
	// an app its own CI deploys isn't built here
	if code := h.run("link", "--app", "api"); code != exitUsage || !strings.Contains(h.err.String(), "api") {
		t.Fatalf("a CI app: %d %s", code, h.said())
	}
}

func TestLinkingAsks(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	h.login(t)
	h.a.tty = true
	// one team: no question; the app: blog (only hosted ones); the environment: 2nd
	h.a.in = strings.NewReader("blog\n2\n")
	if code := h.run("link"); code != 0 {
		t.Fatalf("%d %s", code, h.said())
	}
	if strings.Contains(h.out.String(), "api") {
		t.Fatalf("offered a CI app: %s", h.out.String())
	}
	l, _, _ := config.FindLink(h.a.wd)
	if l.App != stageID {
		t.Fatalf("linked %+v", l)
	}
	// without a terminal it doesn't ask: it says which flags to pass
	h.a.tty = false
	if code := h.run("link"); code != exitUsage || !strings.Contains(h.err.String(), "--app") {
		t.Fatalf("no terminal: %d %s", code, h.said())
	}
}

// project is a linked folder with an app in it.
func project(t *testing.T, h *harness) {
	t.Helper()
	write := func(name, body string) {
		p := filepath.Join(h.a.wd, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(body), 0o644)
	}
	write("go.mod", "module blog\n")
	write("main.go", "package main\n")
	write(".gitignore", "server\n")
	write("server", "a build output: not uploaded")
	if err := config.SaveLink(h.a.wd, config.Link{Team: team1, TeamSlug: "alice", App: blogID, Project: "blog", Environment: "production"}); err != nil {
		t.Fatal(err)
	}
}

func TestDeployingUploadsTheTreeAndFollowsItLive(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	h.login(t)
	project(t, h)
	code := h.run("deploy", "--run", "./server --debug", "--release", "./migrate", "--process", "worker=./work --queue", "--process", "cron=./cron")
	if code != 0 {
		t.Fatalf("%d %s", code, h.said())
	}
	// the tree, as a build unpacks it
	files := untar(t, f.uploads["s1"])
	if _, ignored := files["source/server"]; files["source/main.go"] != "package main\n" || ignored {
		t.Fatalf("uploaded %v", keys(files))
	}
	if _, ok := files["source/.homeport/link.json"]; ok {
		t.Fatal("uploaded the link")
	}
	d := f.deploys[0]
	if d.Source != "s1" || len(d.SHA) != 40 || d.Save || d.Settings.Run != "./server --debug" || d.Settings.Release.String() != "./migrate" ||
		len(d.Settings.Processes) != 2 || d.Settings.Processes[0].Name != "worker" || d.Settings.Processes[0].Run != "./work --queue" {
		t.Fatalf("deployed %+v", d)
	}
	out := h.out.String()
	// each line of the build's log once, as it came
	if strings.Count(out, "compiling") != 1 || strings.Count(out, "==> fetching") != 1 || strings.Count(out, "==> built") != 1 {
		t.Fatalf("the log:\n%s", out)
	}
	if !strings.Contains(out, "https://blog.homeport.app") || !strings.Contains(out, "https://app.homeport.test/alice/blog/production/builds/b1") {
		t.Fatalf("said:\n%s", out)
	}
}

func TestDeployingSavesWhenAsked(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	h.login(t)
	project(t, h)
	if code := h.run("deploy", "--release", "./migrate", "--save", "--unset", "processes"); code != 0 {
		t.Fatalf("%d %s", code, h.said())
	}
	if d := f.deploys[0]; !d.Save || d.Settings.Release.String() != "./migrate" || len(d.Unset) != 1 || d.Unset[0] != "processes" {
		t.Fatalf("%+v", d)
	}
	// emptying needs saving, as in the dashboard
	if code := h.run("deploy", "--unset", "run"); code != exitUsage {
		t.Fatalf("unset without save: %d", code)
	}
	if code := h.run("deploy", "--process", "no-equals"); code != exitUsage {
		t.Fatalf("a bad --process: %d", code)
	}
}

// --release, given again, is another release command, run after the one
// before it; once, it's one, sent as a string as it always was.
func TestDeployingWithSeveralReleaseCommands(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	h.login(t)
	project(t, h)
	if code := h.run("deploy", "--release", "migrate --force", "--release", " db:seed --class=Base "); code != 0 {
		t.Fatalf("%d %s", code, h.said())
	}
	b, _ := json.Marshal(f.deploys[0].Settings)
	if !strings.Contains(string(b), `"release":["migrate --force","db:seed --class=Base"]`) {
		t.Fatalf("sent %s", b)
	}
	if code := h.run("deploy", "--release", "migrate"); code != 0 {
		t.Fatalf("%d %s", code, h.said())
	}
	if b, _ := json.Marshal(f.deploys[1].Settings); !strings.Contains(string(b), `"release":"migrate"`) {
		t.Fatalf("sent %s", b)
	}
	if code := h.run("deploy", "--no-release", "--release", "a", "--release", "b"); code != exitUsage {
		t.Fatalf("both: %d", code)
	}
}

// --no-release: no release command, apart from none said (detect it);
// saved, it's the app's from now on, and --unset release detects it again.
func TestDeployingWithNoRelease(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	h.login(t)
	project(t, h)
	if code := h.run("deploy", "--no-release", "--save"); code != 0 {
		t.Fatalf("%d %s", code, h.said())
	}
	if d := f.deploys[0]; !d.Save || !d.Settings.NoRelease || d.Settings.Release.String() != "" {
		t.Fatalf("%+v", d)
	}
	// a command and none: one or the other
	if code := h.run("deploy", "--no-release", "--release", "./migrate"); code != exitUsage {
		t.Fatalf("both: %d", code)
	}
}

// Exit codes CI can tell apart.
func TestDeployExitCodes(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*fakeAPI, *harness)
		code  int
		says  string
	}{
		{"build failed", func(f *fakeAPI, _ *harness) { f.build, f.reason = "failed", "the build failed" }, exitBuildFailed, "the build failed"},
		{"deploy failed", func(f *fakeAPI, _ *harness) {
			f.steps, f.detail = []string{"deploying", "failed"}, "health check failed: 502"
		}, exitDeployFailed, "health check failed"},
		{"refused", func(f *fakeAPI, _ *harness) {
			f.refuse = &cloud.Error{Status: 400, Message: "this environment deploys from its own CI", Field: "source"}
		}, exitError, "its own CI"},
		{"signed out", func(_ *fakeAPI, h *harness) { config.RemoveCredentials() }, exitSignedOut, "homeport login"},
		{"not linked", func(_ *fakeAPI, h *harness) { os.RemoveAll(filepath.Join(h.a.wd, ".homeport")) }, exitUsage, "homeport link"},
	}
	for _, c := range cases {
		f := newFakeAPI(t)
		h := newHarness(t, f)
		h.login(t)
		project(t, h)
		c.setup(f, h)
		if code := h.run("deploy"); code != c.code || !strings.Contains(h.said(), c.says) {
			t.Errorf("%s: %d, want %d; said %s", c.name, code, c.code, h.said())
		}
	}
}

// What to do about a deploy that failed is said last, where it's read: a
// failure's own lines may run long.
func TestDeploySaysWhatToDo(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	h.login(t)
	project(t, h)
	f.steps, f.detail = []string{"deploying", "failed"}, "release hook failed"
	f.hint = "homeport added Postgres: deploy again to use it"
	if code := h.run("deploy"); code != exitDeployFailed || !strings.HasSuffix(strings.TrimSpace(h.said()), "Hint: "+f.hint) {
		t.Errorf("a failed deploy: %d, said %s", code, h.said())
	}
	cs := mcpSession(t, h, &person{})
	if text, _ := callTool(t, cs, "deploy_status", map[string]any{"team": "alice", "build": "b1"}); !strings.Contains(text, f.hint) {
		t.Errorf("an assistant isn't told: %s", text)
	}
}

func TestLiveDeploySaysItsHint(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	h.login(t)
	project(t, h)
	f.hint = "its processes don't run on Free"
	if code := h.run("deploy"); code != 0 || !strings.HasSuffix(strings.TrimSpace(h.said()), "Hint: "+f.hint) {
		t.Errorf("a live deploy: %d, said %s", code, h.said())
	}
}

func TestDeployingWithoutWaiting(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	h.login(t)
	project(t, h)
	if code := h.run("deploy", "--detach"); code != 0 || f.buildGet != 0 || !strings.Contains(h.out.String(), "/builds/b1") {
		t.Fatalf("%d (polled %d) %s", code, f.buildGet, h.said())
	}
}

func TestALogShowsOnlyWhatsNew(t *testing.T) {
	for _, c := range []struct{ prev, cur, want string }{
		{"", "a\nb\n", "a\nb\n"},
		{"a\nb\n", "a\nb\nc\n", "c\n"},
		{"a\nb\n", "a\nb\n", ""},
		// the tail moved past what was printed: the new end, without repeating
		{strings.Repeat("x", 300) + "\nold end\n", strings.Repeat("x", 100) + "\nold end\nnew\n", "new\n"},
		// nothing in common: more came than the tail holds
		{"gone\n", "all new\n", "…\nall new\n"},
	} {
		if got := logDelta(c.prev, c.cur); got != c.want {
			t.Errorf("logDelta(%q, %q) = %q, want %q", c.prev, c.cur, got, c.want)
		}
	}
}

func untar(t *testing.T, b []byte) map[string]string {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("not gzip: %v", err)
	}
	out := map[string]string{}
	tr := tar.NewReader(zr)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(tr)
		out[h.Name] = string(body)
	}
}

func keys(m map[string]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

// A token goes only to the API it was given by: HOMEPORT_API pointing
// elsewhere is signed out there, not a way to send it anywhere.
func TestATokenGoesOnlyWhereItWasGiven(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	h.login(t)
	other := newFakeAPI(t)
	t.Setenv("HOMEPORT_API", other.srv.URL)
	if code := h.run("whoami"); code != exitSignedOut || !strings.Contains(h.err.String(), f.srv.URL) {
		t.Fatalf("another API: %d %s", code, h.said())
	}
	// signing in there logs the old token out where it was given, not there
	h.login(t)
	if len(f.revoked) != 1 || len(other.revoked) != 0 {
		t.Fatalf("revoked at its own %v, at the other %v", f.revoked, other.revoked)
	}
	// plain http is refused but on this computer
	t.Setenv("HOMEPORT_API", "http://api.example.com")
	if code := h.run("login"); code != exitUsage || !strings.Contains(h.err.String(), "https") {
		t.Fatalf("http: %d %s", code, h.said())
	}
}

// The browser is handed only a web page: the addresses come from the API, and
// a file:// path, an app's own scheme or a leading "-" (an option to open)
// would reach the opener. Refused, the address is said for the person to
// open themselves. A stub opener stands in for the real one.
func TestOnlyAWebPageIsOpened(t *testing.T) {
	bin := t.TempDir()
	opened := filepath.Join(t.TempDir(), "opened")
	stub := "#!/bin/sh\necho \"$@\" >> " + opened + "\n"
	for _, name := range []string{"open", "xdg-open"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(stub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	t.Setenv("DISPLAY", ":0")
	for _, u := range []string{
		"file:///etc/passwd",
		"vscode://open?file=x",
		"-a Calculator",
		"http://example.com/device",
		"https:///no-host",
		"javascript:alert(1)",
	} {
		if err := openBrowser(u); err == nil || !strings.Contains(err.Error(), u) {
			t.Errorf("%q: %v", u, err)
		}
	}
	for _, u := range []string{"https://homeport.sh/device?code=AB", "http://127.0.0.1:8080/device", "http://localhost/x"} {
		if err := openBrowser(u); err != nil {
			t.Errorf("%q: %v", u, err)
		}
	}
	// the opener is started, not waited for
	var b []byte
	for deadline := time.Now().Add(5 * time.Second); strings.Count(string(b), "\n") < 3 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		b, _ = os.ReadFile(opened)
	}
	if got := strings.Count(string(b), "\n"); got != 3 || strings.Contains(string(b), "file:") || strings.Contains(string(b), "Calculator") {
		t.Fatalf("opened:\n%s", b)
	}
}

// Without a terminal, a question with a default takes it: CI and the MCP
// server link production without --env.
func TestWithoutATerminalTheDefaultIsTaken(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	h.login(t)
	if code := h.run("link", "--app", "blog"); code != 0 {
		t.Fatalf("%d %s", code, h.said())
	}
	if l, _, _ := config.FindLink(h.a.wd); l.Environment != "production" {
		t.Fatalf("%+v", l)
	}
}

func TestDeployingSaysWhatSecretsItLeftOut(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	h.login(t)
	project(t, h)
	os.WriteFile(filepath.Join(h.a.wd, ".env"), []byte("KEY=s3cret"), 0o644)
	if code := h.run("deploy"); code != 0 {
		t.Fatalf("%d %s", code, h.said())
	}
	if _, ok := untar(t, f.uploads["s1"])["source/.env"]; ok {
		t.Fatal("uploaded .env")
	}
	if !strings.Contains(h.said(), "left out .env") {
		t.Fatalf("didn't say: %s", h.said())
	}
}

// `homeport token create --help` says where the token is listed: the team's
// API tokens page, not Account → CLI sessions (a person's devices).
func TestTokenCreateHelpNamesTheAPITokensPage(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	h.run("token", "create", "--help")
	said := h.said()
	if !strings.Contains(said, "its name on the team's API tokens page") || strings.Contains(said, "CLI sessions") {
		t.Fatalf("token create --help: %s", said)
	}
}

// `homeport token create`: a named token for CI, printed once to stdout and
// nowhere else - for one environment, picked as deploy picks one: the
// flags, else this folder's link, else asked.
func TestMakingATokenForCI(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	h.login(t)
	if code := h.run("token", "create", "--name", "github-actions", "--team", "alice", "--app", "blog", "--env", "staging"); code != 0 {
		t.Fatalf("%d %s", code, h.said())
	}
	if strings.TrimSpace(h.out.String()) != "hpcli_ci-token" || strings.Contains(h.err.String(), "hpcli_") || !strings.Contains(h.err.String(), "alice/blog (staging)") {
		t.Fatalf("out %q err %q", h.out.String(), h.err.String())
	}
	if f.tokenNames[0] != "github-actions" || f.tokenFor[0] != team1+"/"+stageID {
		t.Fatalf("%v %v", f.tokenNames, f.tokenFor)
	}
	// one its own CI deploys can have one too: its variables, its rollbacks
	if code := h.run("token", "create", "--name", "gha", "--app", "api"); code != 0 || f.tokenFor[1] != team1+"/"+apiID {
		t.Fatalf("its own CI's: %d %s %v", code, h.said(), f.tokenFor)
	}
	// no flags and no link, no terminal: which app, it says
	if code := h.run("token", "create", "--name", "gha"); code != exitUsage || !strings.Contains(h.err.String(), "--app") || len(f.tokenFor) != 2 {
		t.Fatalf("nothing picked: %d %s", code, h.said())
	}
	// this folder's link
	project(t, h)
	if code := h.run("token", "create", "--name", "gha"); code != 0 || f.tokenFor[2] != team1+"/"+blogID {
		t.Fatalf("linked: %d %s %v", code, h.said(), f.tokenFor)
	}
	if code := h.run("token", "create"); code != exitUsage {
		t.Fatalf("no name: %d", code)
	}
}

// A link's names are only labels: what it deploys is the environment its
// ids name, said by the API's names - and a link whose labels disagree with
// them (edited, or stale) is refused rather than shown as something else.
func TestALinkIsCheckedAgainstTheAPI(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	h.login(t)
	project(t, h)
	// the ids say production; the labels say staging
	config.SaveLink(h.a.wd, config.Link{Team: team1, TeamSlug: "alice", App: blogID, Project: "blog", Environment: "staging"})
	if code := h.run("deploy"); code != exitUsage || !strings.Contains(h.err.String(), "production") || len(f.deploys) != 0 || len(f.uploads) != 0 {
		t.Fatalf("a mislabelled link: %d %s", code, h.said())
	}
	config.SaveLink(h.a.wd, config.Link{Team: team1, TeamSlug: "alice", App: blogID, Project: "blog", Environment: "production"})
	if code := h.run("deploy"); code != 0 || !strings.Contains(h.out.String(), "alice/blog (production)") {
		t.Fatalf("%d %s", code, h.said())
	}
}
