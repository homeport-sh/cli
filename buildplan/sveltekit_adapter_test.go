package buildplan_test

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/homeport-sh/cli/buildplan"
)

// SvelteKit's adapter-auto, the starter's: told it's on a host whose adapter
// is adapter-node, during the build only, it installs that and makes its
// server.
func TestSvelteKitsAdapterAutoBuildsANodeServer(t *testing.T) {
	const pkg = `{"scripts":{"build":"vite build","dev":"vite dev"%s},"dependencies":{"hono":"^4"},"devDependencies":{"@sveltejs/kit":"^3","@sveltejs/adapter-auto":"^8","svelte":"^5","vite":"^8"}}`
	const vite = "import adapter from '@sveltejs/adapter-auto';\nexport default defineConfig({ plugins: [sveltekit({ adapter: adapter() })] });\n"
	plain := strings.Replace(pkg, "%s", "", 1)
	for name, c := range map[string]struct {
		files map[string]string
		s     buildplan.Settings
		run   string
		build string
	}{
		"npm, vite.config":        {js(plain, "vite.config.ts", vite), buildplan.Settings{}, "--import ./.homeport/boot.mjs build/index.js", "npm run build"},
		"bun.lock, svelte.config": {js(plain, "bun.lock", "{}", "svelte.config.js", "import adapter from '@sveltejs/adapter-auto';\nexport default { kit: { adapter: adapter() } };\n"), buildplan.Settings{}, "--import ./.homeport/boot.mjs build/index.js", "bun run build"},
		"on Bun":                  {js(plain, "bun.lock", "{}", "vite.config.ts", vite), buildplan.Settings{Runtime: "bun"}, "--preload ./.homeport/boot.mjs build/index.js", "bun run build"},
		"started as the docs say": {js(strings.Replace(pkg, "%s", `,"start":"node build"`, 1), "vite.config.ts", vite), buildplan.Settings{}, "--import ./.homeport/boot.mjs build/index.js", "npm run build"},
	} {
		p := detect(t, c.files, c.s)
		if p.Kind != buildplan.Bundle || p.Framework != "SvelteKit" || p.Run != c.run {
			t.Errorf("%s: %+v", name, p)
		}
		if !strings.Contains(p.Command, "export GCP_BUILDPACKS=1 && "+c.build+" && unset GCP_BUILDPACKS && ") {
			t.Errorf("%s: %s", name, p.Command)
		}
		if want := []buildplan.PlanAsset{{From: "build/client/_app/immutable", At: "/_app/immutable"}}; !reflect.DeepEqual(p.Assets, want) {
			t.Errorf("%s: assets %+v", name, p.Assets)
		}
		if strings.Contains(p.Install, "GCP_BUILDPACKS") {
			t.Errorf("%s: %s", name, p.Install)
		}
		// an adapter-auto that knows no such host makes nothing: said by the
		// build, with the file to change
		if says := "set it in vite.config.ts"; c.files["vite.config.ts"] != "" && !strings.Contains(p.Command, says) {
			t.Errorf("%s: no %q in %s", name, says, p.Command)
		}
	}
	// an adapter of its own: nothing is set
	for _, a := range []string{"adapter-node", "adapter-bun", "adapter-static"} {
		p := detect(t, js(`{"scripts":{"build":"vite build"},"devDependencies":{"@sveltejs/kit":"^3","@sveltejs/adapter-auto":"^8","@sveltejs/`+a+`":"^6","vite":"^8"}}`, "bun.lock", "{}",
			"vite.config.ts", strings.Replace(vite, "adapter-auto", a, 1)), buildplan.Settings{})
		if strings.Contains(p.Command, "GCP_BUILDPACKS") {
			t.Errorf("%s: %s", a, p.Command)
		}
	}
	// set to a static site: built as it is
	p := detect(t, js(plain, "vite.config.ts", vite), buildplan.Settings{Kind: buildplan.Static, Output: "out"})
	if p.Kind != buildplan.Static || strings.Contains(p.Command, "GCP_BUILDPACKS") {
		t.Errorf("a static site: %+v", p)
	}
}

// No adapter at all builds nothing homeport can run: refused, with the
// adapters that do, naming the config the app has.
func TestSvelteKitWithoutAnAdapterIsRefused(t *testing.T) {
	const pkg = `{"scripts":{"build":"vite build"},"devDependencies":{"@sveltejs/kit":"^2","svelte":"^5","vite":"^6"}}`
	for file, body := range map[string]string{
		"svelte.config.js": "export default { kit: {} };\n",
		"vite.config.ts":   "export default defineConfig({ plugins: [sveltekit()] });\n",
	} {
		_, err := buildplan.Detect(repo(js(pkg, file, body)), buildplan.Settings{})
		if err == nil {
			t.Errorf("%s: not refused", file)
			continue
		}
		for _, want := range []string{"@sveltejs/adapter-node", "adapter-bun", "adapter-static", "set it in " + file} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: no %q in %v", file, want, err)
			}
		}
		// a start command says what runs
		if _, err := buildplan.Detect(repo(js(pkg, file, body)), buildplan.Settings{Run: "node server.js"}); err != nil {
			t.Errorf("%s, with a start command: %v", file, err)
		}
	}
}

// adapter-node, adapter-bun and adapter-static are unaffected.
func TestSvelteKitWithAServerAdapterStillDetects(t *testing.T) {
	for adapter, want := range map[string]string{"adapter-node": buildplan.Bundle, "adapter-bun": buildplan.Bundle, "adapter-static": buildplan.Static} {
		files := js(`{"scripts":{"build":"vite build"},"devDependencies":{"@sveltejs/kit":"^2","svelte":"^5","vite":"^6","@sveltejs/`+adapter+`":"^1"}}`,
			"bun.lock", "{}", "svelte.config.js", "import adapter from '@sveltejs/"+adapter+"';\nexport default { kit: { adapter: adapter() } };\n")
		p, err := buildplan.Detect(repo(files), buildplan.Settings{})
		if err != nil || p.Kind != want || p.Framework != "SvelteKit" {
			t.Errorf("%s: %+v %v", adapter, p, err)
		}
	}
}

// A start script that runs a file outside the adapter's folder is a server
// of the app's own, around the adapter's handler (SvelteKit's docs' custom
// server): it's what runs. One that runs the adapter's server, a preview, or
// what needs a shell leaves the adapter's.
func TestASvelteKitAppsOwnServerRuns(t *testing.T) {
	const pkg = `{"scripts":{"build":"vite build","start":"%s"},"dependencies":{"express":"^5","tsx":"^4"},"devDependencies":{"@sveltejs/kit":"^2","@sveltejs/%s":"^5","vite":"^8"}}`
	const vite = "import adapter from '@sveltejs/%s';\nexport default defineConfig({ plugins: [sveltekit({ adapter: adapter(%s) })] });\n"
	const node, bun = "--import ./.homeport/boot.mjs ", "--preload ./.homeport/boot.mjs "
	app := func(adapter, options, start string) map[string]string {
		return js(fmt.Sprintf(pkg, start, adapter), "bun.lock", "{}", "server.js", "import { handler } from './build/handler.js';\n",
			"server.ts", "", "vite.config.ts", fmt.Sprintf(vite, adapter, options))
	}
	for _, c := range []struct {
		adapter, options, start, run string
		own                          bool
	}{
		{"adapter-node", "", "node server.js", node + "server.js", true},
		{"adapter-node", "", "NODE_ENV=production node --enable-source-maps ./server.js --quiet", node + "--enable-source-maps ./server.js --quiet", true},
		{"adapter-node", "", "bun server.ts", bun + "server.ts", true},
		{"adapter-node", "", "tsx server.ts", node + ".homeport/start.mjs server.ts", true},
		{"adapter-node", "{ out: 'dist' }", "node server.js", node + "server.js", true},
		{"adapter-auto", "", "node server.js", node + "server.js", true},
		{"adapter-bun", "", "bun server.ts", bun + "server.ts", true},
		{"adapter-node", "", "node build", node + "build/index.js", false},
		{"adapter-node", "", "node ./build/index.js", node + "build/index.js", false},
		{"adapter-node", "", "ORIGIN=https://x.com node build", node + "build/index.js", false},
		{"adapter-node", "{ out: 'dist' }", "node dist", node + "dist/index.js", false},
		{"adapter-node", "", "vite preview", node + "build/index.js", false},
		{"adapter-node", "", "vite preview --config vite.config.ts", node + "build/index.js", false},
		{"adapter-node", "", "node migrate.js && node build", node + "build/index.js", false},
	} {
		p := detect(t, app(c.adapter, c.options, c.start), buildplan.Settings{})
		if p.Run != c.run || p.Framework != "SvelteKit" {
			t.Errorf("%s(%s), %s: %s runs %q, want %q", c.adapter, c.options, c.start, p.Framework, p.Run, c.run)
		}
		// its code may run before a page: the edge serves none for it
		if c.adapter != "adapter-bun" && strings.Contains(p.Command, ".homeport-public.mjs") == c.own {
			t.Errorf("%s(%s), %s: prerendered pages: %s", c.adapter, c.options, c.start, p.Command)
		}
		if strings.Contains(p.Command, "GCP_BUILDPACKS") != (c.adapter == "adapter-auto") {
			t.Errorf("%s, %s: %s", c.adapter, c.start, p.Command)
		}
	}
	// a file that isn't there fails the build, not the deploy
	if p := detect(t, app("adapter-node", "", "node dist/server.js"), buildplan.Settings{}); !strings.Contains(p.Command, "the start script runs dist/server.js: there is no such file") {
		t.Errorf("%s", p.Command)
	}
	// a variable before it is refused, as for any app
	if _, err := buildplan.Detect(repo(app("adapter-node", "", "BODY=1 node server.js")), buildplan.Settings{}); err == nil || !strings.Contains(err.Error(), "sets BODY") {
		t.Errorf("%v", err)
	}
	// a dev script isn't what runs
	files := app("adapter-node", "", "x")
	files["package.json"] = strings.Replace(files["package.json"], `"start":"x"`, `"dev":"bun server.ts"`, 1)
	if p := detect(t, files, buildplan.Settings{}); !strings.HasSuffix(p.Run, " build/index.js") {
		t.Errorf("a dev script: %s", p.Run)
	}
	// a start command still wins
	if p := detect(t, app("adapter-node", "", "node server.js"), buildplan.Settings{Run: "node other.js"}); !strings.Contains(p.Run, "other.js") {
		t.Errorf("%s", p.Run)
	}
}
