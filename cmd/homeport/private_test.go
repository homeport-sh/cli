package main

import (
	"strings"
	"testing"

	"github.com/homeport-sh/cli/internal/config"
)

// `homeport deploy --private` makes an app only the team's own reach, says
// so when it asks, and says the address they reach it at once it's live.
func TestDeployMakesAPrivateApp(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	h.login(t)
	unlinked(t, h, "inner")
	h.a.tty = true
	h.a.in = strings.NewReader("y\n")
	if code := h.run("deploy", "--private"); code != 0 {
		t.Fatalf("deploy: %d %s", code, h.said())
	}
	if len(f.created) != 1 || !f.created[0].Private || len(f.deploys) != 1 {
		t.Fatalf("created %+v, deploys %d", f.created, len(f.deploys))
	}
	if said := h.said(); !strings.Contains(said, `No app "inner" on team "alice". Create it, private to the team's own apps? [y/N]`) ||
		!strings.Contains(said, "Live: http://inner.internal, for alice's own apps alone") || strings.Contains(said, "https://inner.homeport.app") {
		t.Fatalf("said %s", said)
	}
	// again, --private is what it is already
	if code := h.run("deploy", "--private", "--detach"); code != 0 || len(f.created) != 1 {
		t.Fatalf("again: %d %s", code, h.said())
	}
}

// --private doesn't change an app the team has, nor deploy one that's
// public as if it had.
func TestPrivateIsForAnAppBeingMade(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	h.login(t)
	unlinked(t, h, "blog-src")
	for _, cmd := range [][]string{{"deploy", "--app", "blog", "--env", "production", "--private"}, {"link", "--app", "blog", "--env", "production", "--private"}} {
		if code := h.run(cmd...); code != exitUsage || len(f.deploys) != 0 || !strings.Contains(h.said(), "Settings") {
			t.Fatalf("%v: %d %s", cmd, code, h.said())
		}
		if _, _, err := config.FindLink(h.a.wd); err == nil {
			t.Fatalf("%v linked the folder", cmd)
		}
	}
	// a folder linked to it
	if code := h.run("link", "--app", "blog", "--env", "production"); code != 0 {
		t.Fatal(h.said())
	}
	if code := h.run("deploy", "--private"); code != exitUsage || len(f.deploys) != 0 {
		t.Fatalf("linked: %d %s", code, h.said())
	}
}

// An API that made the app public all the same: said, and nothing deployed.
func TestAPrivateAppMadePublicIsntDeployed(t *testing.T) {
	f := newFakeAPI(t)
	f.noPrivate = true
	h := newHarness(t, f)
	h.login(t)
	unlinked(t, h, "inner")
	if code := h.run("deploy", "--private", "--yes"); code == 0 || len(f.deploys) != 0 || !strings.Contains(h.said(), "public") {
		t.Fatalf("deploy: %d %s", code, h.said())
	}
}

func TestLinkMakesAPrivateApp(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	h.login(t)
	if code := h.run("link", "--app", "inner", "--private", "--yes"); code != 0 || len(f.created) != 1 || !f.created[0].Private {
		t.Fatalf("link: %d %+v %s", code, f.created, h.said())
	}
}

func TestTheMCPMakesAPrivateApp(t *testing.T) {
	f := newFakeAPI(t)
	h := newHarness(t, f)
	h.login(t)
	unlinked(t, h, "inner")
	yes := &person{approve: true}
	cs := mcpSession(t, h, yes)
	text, isErr := callTool(t, cs, "create_app", map[string]any{"team": "alice", "name": "inner", "private": true})
	if isErr || len(f.created) != 1 || !f.created[0].Private || !strings.Contains(text, "http://inner.internal") || strings.Contains(text, "inner.homeport.app") {
		t.Fatalf("create: %v %s %+v", isErr, text, f.created)
	}
	if len(yes.asked) != 1 || !strings.Contains(yes.asked[0], "private") {
		t.Fatalf("asked %q", yes.asked)
	}
	f.noPrivate = true
	if text, isErr := callTool(t, cs, "create_app", map[string]any{"team": "alice", "name": "inner2", "private": true}); !isErr || !strings.Contains(text, "public") {
		t.Fatalf("made public: %v %s", isErr, text)
	}
}
