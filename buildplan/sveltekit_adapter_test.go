package buildplan_test

import (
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
	// a server of its own is what runs
	p := detect(t, js(strings.Replace(pkg, "%s", `,"start":"node server.js"`, 1), "vite.config.ts", vite), buildplan.Settings{})
	if p.Run != "--import ./.homeport/boot.mjs server.js" || strings.Contains(p.Command, "GCP_BUILDPACKS") {
		t.Errorf("its own server: %+v", p)
	}
	// set to a static site: built as it is
	p = detect(t, js(plain, "vite.config.ts", vite), buildplan.Settings{Kind: buildplan.Static, Output: "out"})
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
