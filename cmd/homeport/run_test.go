package main

import (
	"strings"
	"testing"

	"github.com/homeport-sh/cli/internal/cloud"
)

// `homeport run -- <args>`: started on homeport, what it prints follows
// here a read at a time, and it exits as the command did.
func TestRunFollowsACommandAndExitsAsItDid(t *testing.T) {
	f, h := linkedHarness(t)
	f.runs = []cloud.CommandRun{
		{ID: "cr1", Status: "running", Output: "restoring\n", Next: 10},
		{ID: "cr1", Status: "running", Next: 10},
		{ID: "cr1", Status: "succeeded", Output: "restored 2\n", Next: 21, ExitCode: ptr(0)},
	}
	h.slept = nil
	if code := h.run("run", "--", "artisan", "secrets:restore-legacy"); code != 0 {
		t.Fatalf("%d %s", code, h.said())
	}
	if h.out.String() != "restoring\nrestored 2\n" || !strings.Contains(h.err.String(), "alice/blog (production)") {
		t.Fatalf("out %q err %q", h.out.String(), h.err.String())
	}
	if got := strings.Join(f.runCalls, "|"); got != "POST artisan secrets:restore-legacy 0|GET /cr1?after=0|GET /cr1?after=10|GET /cr1?after=10" {
		t.Errorf("calls %s", got)
	}
	if f.runVia[0] != "" {
		t.Errorf("homeport run said it was MCP's: %q", f.runVia)
	}
	if len(h.slept) != 2 || h.slept[0] != runEvery {
		t.Errorf("slept %v", h.slept)
	}

	// failed: the command's own exit code
	f.runCalls, f.runs = nil, []cloud.CommandRun{{ID: "cr1", Status: "failed", Output: "no such table\n", Next: 14, ExitCode: ptr(3), DurationMS: ptr(int64(2100))}}
	if code := h.run("run", "--timeout", "5m", "artisan", "migrate"); code != 3 || !strings.Contains(h.said(), "exited 3 after 2s") {
		t.Fatalf("failed: %d %s", code, h.said())
	}
	if f.runCalls[0] != "POST artisan migrate 300" {
		t.Errorf("timeout sent %s", f.runCalls[0])
	}
	f.runs = []cloud.CommandRun{{ID: "cr1", Status: "timed_out", TimeoutSeconds: 600}}
	if code := h.run("run", "--", "artisan", "slow"); code != exitTimeout {
		t.Fatalf("timed out: %d %s", code, h.said())
	}
	f.runs = []cloud.CommandRun{{ID: "cr1", Status: "lost", Reason: "its host went down mid-run"}}
	if code := h.run("run", "--", "artisan", "x"); code != exitError || !strings.Contains(h.said(), "its host went down") {
		t.Fatalf("lost: %d %s", code, h.said())
	}

	// refused as homeport says, and a bad line before asking at all
	f.runRefuse = &cloud.Error{Status: 409, Message: "a command is running in this app: one at a time"}
	if code := h.run("run", "--", "artisan", "x"); code != exitError || !strings.Contains(h.said(), "one at a time") {
		t.Fatalf("busy: %d %s", code, h.said())
	}
	for _, args := range [][]string{{"run"}, {"run", "--timeout", "5s", "x"}, {"run", "--timeout", "2h", "x"}} {
		if code := h.run(args...); code != exitUsage {
			t.Errorf("%v: %d %s", args, code, h.said())
		}
	}
}
