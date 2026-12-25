package buildplan_test

import (
	"strings"
	"testing"

	"github.com/homeport-sh/cli/buildplan"
)

// npm init writes "main": "index.js" whatever the app's file is: Express's
// own guide then has you write app.js, and no start script. What's there is
// what runs; package.json's main is when it's there, or the build makes it.
func TestAMainThatIsntThereIsTheServerFileThatIs(t *testing.T) {
	const express = `{"main":"index.js","scripts":{"test":"exit 1"},"dependencies":{"express":"^5"}}`
	const boot = "--import ./.homeport/boot.mjs "
	for name, c := range map[string]struct {
		files map[string]string
		run   string
	}{
		"app.js":                 {js(express, "app.js", "x"), "app.js"},
		"server.js":              {js(express, "server.js", "x"), "server.js"},
		"main is there":          {js(express, "index.js", "x", "app.js", "x"), "index.js"},
		"main without its .js":   {js(`{"main":"lib/web","dependencies":{"express":"^5"}}`, "lib/web.js", "x", "app.js", "x"), "lib/web"},
		"Bun, without its .ts":   {js(`{"main":"src/web","engines":{"bun":"1"},"dependencies":{"express":"^5"}}`, "bun.lock", "{}", "src/web.ts", "x"), "src/web"},
		"Elysia's src/index.js":  {js(`{"module":"src/index.js","dependencies":{"elysia":"latest"}}`, "bun.lock", "{}", "src/index.ts", "x"), "src/index.js"},
		"main is a folder":       {js(`{"main":"./lib","dependencies":{"express":"^5"}}`, "lib/index.js", "x", "app.js", "x"), "./lib"},
		"the build makes main":   {js(`{"main":"dist/index.js","scripts":{"build":"tsc"},"dependencies":{"express":"^5"}}`, "app.js", "x"), "dist/index.js"},
		"no main, Node's own":    {js(`{"dependencies":{"express":"^5"}}`, "index.js", "x"), "index.js"},
		"no main, app.js":        {js(`{"dependencies":{"express":"^5"}}`, "app.js", "x"), "app.js"},
		"a start script says so": {js(`{"main":"index.js","scripts":{"start":"node web.js"},"dependencies":{"express":"^5"}}`, "app.js", "x", "web.js", "x"), "web.js"},
	} {
		p := detect(t, c.files, buildplan.Settings{})
		if want := strings.Replace(boot, "--import", map[string]string{"node": "--import", "bun": "--preload"}[p.Runtime], 1) + c.run; p.Run != want {
			t.Errorf("%s: runs %q, want %q", name, p.Run, want)
		}
		if there := !strings.HasPrefix(name, "the build"); there == strings.Contains(p.Command, "package.json's main is") {
			t.Errorf("%s: %s", name, p.Command)
		}
	}
}

// A main nothing makes fails the build, saying so, not the deploy after it
// with Node's stack trace.
func TestABuildWithoutItsMainSaysSo(t *testing.T) {
	const says = "homeport: package.json's main is dist/index.js, which isn't there"
	main := js(`{"main":"dist/index.js","scripts":{"build":"tsc"},"dependencies":{"express":"^5"}}`)
	if p := detect(t, main, buildplan.Settings{}); !strings.Contains(p.Command, says) || strings.Index(p.Command, says) < strings.Index(p.Command, "npm run build") {
		t.Errorf("no %q after the build in %s", says, p.Command)
	}
	if p := detect(t, main, buildplan.Settings{Run: "node server.js"}); strings.Contains(p.Command, says) {
		t.Errorf("a start command runs, not main: %s", p.Command)
	}
}

// A language homeport doesn't run is said to be one, not a list of files
// to add; the request form is where to ask for it.
func TestALanguageHomeportDoesntRunIsNamed(t *testing.T) {
	for file, language := range map[string]string{"Gemfile": "Ruby", "mix.exs": "Elixir", "pom.xml": "Java", "build.gradle": "Java", "build.gradle.kts": "Java"} {
		_, err := buildplan.Detect(repo(map[string]string{file: "x", "README.md": "x"}), buildplan.Settings{})
		if err == nil || !strings.Contains(err.Error(), "homeport doesn't run "+language+" apps yet ("+file+")") || !strings.Contains(err.Error(), "homeport.sh/") {
			t.Errorf("%s: %v", file, err)
		}
	}
	// beside a project it can build, it's nothing
	if p := detect(t, map[string]string{"go.mod": "module x\n\ngo 1.27\n", "main.go": "package main\nfunc main() {}\n", "Gemfile": "x"}, buildplan.Settings{}); p.Framework != "Go" {
		t.Errorf("%+v", p)
	}
}
