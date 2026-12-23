package buildplan_test

import (
	"strings"
	"testing"

	"github.com/homeport-sh/cli/buildplan"
)

// A Bun or Node bundle's commands are args to its bin, which is bun or node
// itself: one typed as in a terminal (bun server.ts) was `bun bun
// server.ts`, which prints the file bundled instead of running it.
func TestJavaScriptCommandsAsTyped(t *testing.T) {
	const scripts = `{"scripts":{"start":"bun server.ts","serve":"bun other.ts --all","shell":"a && b"}}`
	bun := map[string]string{"package.json": scripts, "bun.lock": "{}", "server.ts": "", "other.ts": "", "worker.ts": ""}
	node := map[string]string{"package.json": `{"scripts":{"start":"node server.js"}}`, "package-lock.json": "{}", "server.js": ""}
	const bunBoot, nodeBoot = "--preload ./.homeport/boot.mjs ", "--import ./.homeport/boot.mjs "

	for name, c := range map[string]struct {
		files     map[string]string
		run, want string
	}{
		"bun and a file":           {bun, "bun other.ts", bunBoot + "other.ts"},
		"bun run and a file":       {bun, "bun run other.ts --port $PORT", bunBoot + "other.ts --port $PORT"},
		"bun's own flags":          {bun, "bun --smol other.ts", bunBoot + "--smol other.ts"},
		"a script":                 {bun, "bun run serve", bunBoot + "other.ts --all"},
		"the start script":         {bun, "bun start", bunBoot + "server.ts"},
		"npm run":                  {bun, "npm run serve", bunBoot + "other.ts --all"},
		"node and a file":          {node, "node server.js", nodeBoot + "server.js"},
		"npm start":                {node, "npm start", nodeBoot + "server.js"},
		"what the script says":     {bun, "", bunBoot + "server.ts"},
		"args to bin, as they are": {bun, "other.ts", "other.ts"},
		"flags alone":              {bun, "bun --version", "--version"},
	} {
		if p := detect(t, c.files, buildplan.Settings{Run: c.run}); p.Run != c.want {
			t.Errorf("%s: %q starts as %q, want %q", name, c.run, p.Run, c.want)
		}
	}

	// one that can't run in the sandbox fails the build, saying so
	for cmd, says := range map[string]string{
		"bun run shell":    "without a shell",
		"npm run nothing":  "without a shell",
		"npx serve public": "a dependency's command",
	} {
		if _, err := buildplan.Detect(repo(bun), buildplan.Settings{Run: cmd}); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%q: %v, want it to say %q", cmd, err, says)
		}
	}
	// it says the runtime, when the project doesn't
	if p := detect(t, map[string]string{"package.json": `{"name":"a"}`, "package-lock.json": "{}", "server.ts": ""}, buildplan.Settings{Run: "bun server.ts"}); p.Runtime != "bun" || p.Run != bunBoot+"server.ts" {
		t.Errorf("no start script: %s runs %q", p.Runtime, p.Run)
	}

	p := detect(t, bun, buildplan.Settings{
		Release:   buildplan.One("bun worker.ts migrate"),
		Processes: []buildplan.Process{{Name: "worker", Run: "bun run worker.ts"}},
	})
	if got := p.Release.String(); got != "worker.ts migrate" {
		t.Errorf("the release command is %q", got)
	}
	if got := p.Processes[0].Run; got != "worker.ts" {
		t.Errorf("the process runs %q", got)
	}

	bun["homeport.yaml"] = "run: bun other.ts\ncrons:\n  tidy: {command: bun worker.ts tidy, schedule: '0 4 * * *'}\n"
	p = detect(t, bun, buildplan.Settings{})
	if p.Run != bunBoot+"other.ts" {
		t.Errorf("homeport.yaml's run starts as %q", p.Run)
	}
	if len(p.Crons) != 1 || p.Crons[0].Command != "worker.ts tidy" {
		t.Errorf("homeport.yaml's cron runs %+v", p.Crons)
	}

	// npm start on a framework's app is how homeport starts it anyway
	next := map[string]string{"package.json": `{"scripts":{"build":"next build","start":"next start"},"dependencies":{"next":"16"}}`, "package-lock.json": "{}"}
	own, typed := detect(t, next, buildplan.Settings{}).Run, detect(t, next, buildplan.Settings{Run: "npm start"}).Run
	if own == "" || typed != own {
		t.Errorf("npm start on Next.js runs %q, want %q", typed, own)
	}
}
