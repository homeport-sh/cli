package buildplan_test

import (
	"strings"
	"testing"

	"github.com/homeport-sh/cli/buildplan"
)

// SvelteKit's adapter-auto (the starter's default) or no adapter at all
// builds nothing homeport can run: refused, with the adapters that do. Its
// own start script, or a start command, still runs.
func TestSvelteKitWithoutAServerAdapterIsRefused(t *testing.T) {
	const pkg = `{"scripts":{"build":"vite build","dev":"vite dev"},"devDependencies":{"@sveltejs/kit":"^2","@sveltejs/vite-plugin-svelte":"^5","svelte":"^5","vite":"^6"%s}}`
	for name, files := range map[string]map[string]string{
		"adapter-auto": js(strings.Replace(pkg, "%s", `,"@sveltejs/adapter-auto":"^6"`, 1),
			"svelte.config.js", "import adapter from '@sveltejs/adapter-auto';\nexport default { kit: { adapter: adapter() } };\n"),
		"adapter-auto, bun.lock": js(strings.Replace(pkg, "%s", `,"@sveltejs/adapter-auto":"^6"`, 1), "bun.lock", "{}",
			"svelte.config.js", "import adapter from '@sveltejs/adapter-auto';\nexport default { kit: { adapter: adapter() } };\n"),
		"no adapter": js(strings.Replace(pkg, "%s", "", 1), "svelte.config.js", "export default { kit: {} };\n"),
	} {
		_, err := buildplan.Detect(repo(files), buildplan.Settings{})
		if err == nil {
			t.Errorf("%s: not refused", name)
			continue
		}
		for _, want := range []string{"adapter-auto can't pick a server here", "@sveltejs/adapter-node", "adapter-bun", "adapter-static", "svelte.config.js"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: no %q in %v", name, want, err)
			}
		}
	}
	// a start command says what runs
	files := js(strings.Replace(pkg, "%s", `,"@sveltejs/adapter-auto":"^6"`, 1),
		"svelte.config.js", "import adapter from '@sveltejs/adapter-auto';\nexport default { kit: { adapter: adapter() } };\n")
	if _, err := buildplan.Detect(repo(files), buildplan.Settings{Run: "node server.js"}); err != nil {
		t.Errorf("with a start command: %v", err)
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

// New SvelteKit projects set the adapter in vite.config, with no
// svelte.config.js: the refusal names the file that's there.
func TestSvelteKitsRefusalNamesTheConfigTheAppHas(t *testing.T) {
	_, err := buildplan.Detect(repo(js(`{"scripts":{"build":"vite build"},"devDependencies":{"@sveltejs/kit":"^2","@sveltejs/adapter-auto":"^7","vite":"^8"}}`,
		"vite.config.ts", "import adapter from '@sveltejs/adapter-auto';\nexport default defineConfig({ plugins: [sveltekit({ adapter: adapter() })] });\n")), buildplan.Settings{})
	if err == nil || !strings.Contains(err.Error(), "set it in vite.config.ts") {
		t.Fatalf("%v", err)
	}
}
