package buildplan_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/homeport-sh/cli/buildplan"
	"github.com/homeport-sh/cli/envfile"
)

func managedNames(t *testing.T, files map[string]string, s buildplan.Settings) []string {
	t.Helper()
	var out []string
	for _, m := range buildplan.ManagedVars(repo(files), s) {
		out = append(out, m.Name)
	}
	return out
}

// The variables a framework needs the same on every build and every copy,
// which homeport sets for an app, are told from its files: Next.js's action
// key and deployment ID, @vitejs/plugin-rsc's key (from the lockfile, so a
// framework that depends on it - Waku - counts), rsc-kit's signing secret,
// a server-rendered Astro app's key, Laravel's log channel wherever
// Laravel runs, and every app's URL.
func TestTheVariablesAFrameworkNeedsHomeportToSet(t *testing.T) {
	const next = `{"scripts":{"build":"next build"},"dependencies":{"next":"16.4.2","react":"19"}}`
	for name, c := range map[string]struct {
		files map[string]string
		s     buildplan.Settings
		want  []string
	}{
		"Next.js": {js(next), buildplan.Settings{}, []string{"APP_URL", "NEXT_DEPLOYMENT_ID", "NEXT_SERVER_ACTIONS_ENCRYPTION_KEY"}},
		"rsc-kit, bun.lock": {js(`{"dependencies":{"@rsc-kit/core":"0.30.19"},"devDependencies":{"@vitejs/plugin-rsc":"0.5.38","vite":"8"}}`,
			"bun.lock", `{"packages":{"@vitejs/plugin-rsc":["@vitejs/plugin-rsc@0.5.38"]}}`),
			buildplan.Settings{}, []string{"APP_URL", "RSC_ACTION_ENCRYPTION_KEY", "RSC_SIGNING_SECRET", "RSC_TRUST_FORWARDED"}},
		"Waku, transitive, package-lock.json": {js(`{"dependencies":{"waku":"1.0.0-rc.3"}}`,
			"package-lock.json", `{"packages":{"node_modules/waku":{},"node_modules/@vitejs/plugin-rsc":{"version":"0.5.38"}}}`),
			buildplan.Settings{}, []string{"APP_URL", "RSC_ACTION_ENCRYPTION_KEY"}},
		"plugin-rsc, pnpm-lock.yaml": {js(`{"dependencies":{"react-router":"8"}}`,
			"pnpm-lock.yaml", "packages:\n  '@vitejs/plugin-rsc@0.5.38':\n    resolution: {}\n"),
			buildplan.Settings{}, []string{"APP_URL", "RSC_ACTION_ENCRYPTION_KEY"}},
		"plugin-rsc, yarn.lock": {js(`{"dependencies":{"react-router":"8"}}`,
			"yarn.lock", "\"@vitejs/plugin-rsc@^0.5.38\":\n  version \"0.5.38\"\n"),
			buildplan.Settings{}, []string{"APP_URL", "RSC_ACTION_ENCRYPTION_KEY"}},
		"TanStack Start": {js(`{"dependencies":{"@tanstack/react-start":"1.169.3","nitro":"3"}}`,
			"package-lock.json", `{"packages":{"node_modules/@tanstack/react-start":{}}}`),
			buildplan.Settings{}, []string{"APP_URL"}},
		"TanStack Start with RSC": {js(`{"dependencies":{"@tanstack/react-start":"1.169.3","@tanstack/react-start-rsc":"1","@vitejs/plugin-rsc":"0.5.38"}}`,
			"package-lock.json", `{"packages":{"node_modules/@vitejs/plugin-rsc":{}}}`),
			buildplan.Settings{}, []string{"APP_URL", "RSC_ACTION_ENCRYPTION_KEY"}},
		"Astro, server": {js(`{"dependencies":{"astro":"7.4.0","@astrojs/node":"11.1.8"}}`,
			"astro.config.mjs", "export default defineConfig({ output: 'server', adapter: node({ mode: 'standalone' }) })"),
			buildplan.Settings{}, []string{"APP_URL", "ASTRO_KEY"}},
		"Astro, static": {js(`{"dependencies":{"astro":"7.4.0"}}`, "astro.config.mjs", "export default defineConfig({})"),
			buildplan.Settings{}, []string{"APP_URL"}},
		"a plain Vite app": {js(`{"dependencies":{"react":"19"},"devDependencies":{"vite":"8"}}`), buildplan.Settings{}, []string{"APP_URL"}},
		"Better Auth": {js(next[:len(next)-2] + `,"better-auth":"1.4.7"}}`), buildplan.Settings{},
			[]string{"APP_URL", "BETTER_AUTH_SECRET", "BETTER_AUTH_URL", "NEXT_DEPLOYMENT_ID", "NEXT_SERVER_ACTIONS_ENCRYPTION_KEY"}},
		"Better Auth's client alone isn't it": {js(`{"dependencies":{"react":"19","@better-auth/expo":"1"}}`), buildplan.Settings{}, []string{"APP_URL"}},
		"a lockfile that only mentions it": {js(`{"dependencies":{"react":"19"}}`,
			"package-lock.json", `{"packages":{"node_modules/@vitejs/plugin-rsc-helper":{}}}`), buildplan.Settings{}, []string{"APP_URL"}},
		"a Go app": {map[string]string{"go.mod": "module x\n\ngo 1.27\n"}, buildplan.Settings{}, []string{"APP_URL"}},
		"Laravel with rsc-kit in package.json": {laravel(nil, "package.json", `{"dependencies":{"@rsc-kit/core":"0.35.0"}}`, "bun.lock", "{}"),
			buildplan.Settings{}, []string{"APP_URL", "LOG_CHANNEL"}},
		"Laravel":           {laravel(nil), buildplan.Settings{}, []string{"APP_URL", "LOG_CHANNEL"}},
		"Laravel with Vite": {laravel(nil, "package.json", `{"devDependencies":{"vite":"7","laravel-vite-plugin":"2"}}`), buildplan.Settings{}, []string{"APP_URL", "LOG_CHANNEL"}},
		"Laravel in a folder": {map[string]string{"api/composer.json": `{"require":{"laravel/framework":"^12.0"}}`, "api/composer.lock": "{}"},
			buildplan.Settings{Root: "api"}, []string{"APP_URL", "LOG_CHANNEL"}},
		"a PHP app that isn't Laravel": {map[string]string{"composer.json": `{"require":{"symfony/framework-bundle":"^7.0"}}`, "composer.lock": "{}"},
			buildplan.Settings{}, []string{"APP_URL"}},
		"plain PHP": {map[string]string{"index.php": "<?php echo 1;"}, buildplan.Settings{}, []string{"APP_URL"}},
		"Go with rsc-kit in package.json": {map[string]string{"go.mod": "module x\n\ngo 1.27\n", "package.json": `{"dependencies":{"@rsc-kit/core":"0.35.0"}}`, "bun.lock": "{}"},
			buildplan.Settings{}, []string{"APP_URL"}},
		"Next.js in a folder": {map[string]string{"apps/web/package.json": next, "apps/web/package-lock.json": npmLock},
			buildplan.Settings{Root: "apps/web"}, []string{"APP_URL", "NEXT_DEPLOYMENT_ID", "NEXT_SERVER_ACTIONS_ENCRYPTION_KEY"}},
		"plugin-rsc in a workspace's lockfile": {map[string]string{
			"package.json":          `{"workspaces":["apps/*"]}`,
			"bun.lock":              `{"packages":{"@vitejs/plugin-rsc":["@vitejs/plugin-rsc@0.5.38"]}}`,
			"apps/web/package.json": `{"name":"web","dependencies":{"@rsc-kit/core":"0.30.19"}}`,
		}, buildplan.Settings{Root: "apps/web"}, []string{"APP_URL", "RSC_ACTION_ENCRYPTION_KEY", "RSC_SIGNING_SECRET", "RSC_TRUST_FORWARDED"}},
	} {
		got := managedNames(t, c.files, c.s)
		if fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// Each says how it's made, who sees it, whether its availability is fixed,
// and why, in a line the dashboard shows.
func TestHowEachManagedVariableIsMade(t *testing.T) {
	files := js(`{"dependencies":{"next":"16","@rsc-kit/core":"0.30","astro":"7","@astrojs/node":"11","better-auth":"1"}}`,
		"package-lock.json", `{"packages":{"node_modules/@vitejs/plugin-rsc":{}}}`,
		"astro.config.mjs", "export default defineConfig({ output: 'server' })")
	got := map[string]buildplan.ManagedVar{}
	for _, m := range buildplan.ManagedVars(repo(files), buildplan.Settings{}) {
		got[m.Name] = m
		if m.Why == "" {
			t.Errorf("%s: no why", m.Name)
		}
	}
	for name, want := range map[string]struct {
		make      string
		available envfile.Availability
		fixed     bool
		previous  string
	}{
		"NEXT_SERVER_ACTIONS_ENCRYPTION_KEY": {buildplan.MakeKey, envfile.Build, true, ""},
		"NEXT_DEPLOYMENT_ID":                 {buildplan.MakeRelease, envfile.BuildOnly, true, ""},
		"RSC_ACTION_ENCRYPTION_KEY":          {buildplan.MakeKey, envfile.Build, true, ""},
		"RSC_SIGNING_SECRET":                 {buildplan.MakeKey, envfile.Runtime, false, "RSC_SIGNING_SECRET_PREVIOUS"},
		"ASTRO_KEY":                          {buildplan.MakeKey, envfile.BuildOnly, false, ""},
		"RSC_TRUST_FORWARDED":                {buildplan.MakeValue, envfile.Runtime, false, ""},
		"BETTER_AUTH_SECRET":                 {buildplan.MakeKey, envfile.Build, false, ""},
		"BETTER_AUTH_URL":                    {buildplan.MakeReference, envfile.Runtime, false, ""},
	} {
		m, ok := got[name]
		if !ok {
			t.Errorf("%s: missing", name)
			continue
		}
		if m.Make != want.make || m.Available != want.available || m.Fixed != want.fixed || m.Previous != want.previous {
			t.Errorf("%s: %+v, want %+v", name, m, want)
		}
	}
	// homeport's proxy is the one in front of the app, and it writes the
	// visitor's address as the whole X-Forwarded-For: rsc-kit's
	// requestClientIp() is the visitor's when it trusts that one hop
	if v := got["RSC_TRUST_FORWARDED"].Value; v != "1" {
		t.Errorf("RSC_TRUST_FORWARDED = %q, want 1", v)
	}
	// Better Auth's address is the app's own: a reference, so it's whatever
	// APP_URL is - homeport's, or the person's
	if v := got["BETTER_AUTH_URL"].Value; v != "${{APP_URL}}" {
		t.Errorf("BETTER_AUTH_URL = %q, want ${{APP_URL}}", v)
	}
	if !strings.Contains(got["RSC_ACTION_ENCRYPTION_KEY"].Why, `defineEncryptionKey: "process.env.RSC_ACTION_ENCRYPTION_KEY"`) {
		t.Errorf("plugin-rsc's key doesn't say how to wire it: %q", got["RSC_ACTION_ENCRYPTION_KEY"].Why)
	}
}

// Managed returns the entry for a name, so a control plane can tell one of
// homeport's from a person's: the two action keys' availability is fixed
// whoever sets them.
func TestAManagedNameIsKnownWithoutTheApp(t *testing.T) {
	for _, n := range []string{"NEXT_SERVER_ACTIONS_ENCRYPTION_KEY", "NEXT_DEPLOYMENT_ID", "RSC_ACTION_ENCRYPTION_KEY", "RSC_SIGNING_SECRET", "RSC_TRUST_FORWARDED", "ASTRO_KEY", "LOG_CHANNEL", "APP_URL"} {
		if m, ok := buildplan.Managed(n); !ok || m.Name != n {
			t.Errorf("Managed(%q) = %+v, %v", n, m, ok)
		}
	}
	// not homeport's: a person's, or Laravel's own maintenance driver
	// (cache costs a lookup a request; only the app can choose that)
	for _, n := range []string{"DATABASE_URL", "APP_MAINTENANCE_DRIVER"} {
		if _, ok := buildplan.Managed(n); ok {
			t.Errorf("Managed(%s)", n)
		}
	}
	names := buildplan.ManagedNames()
	if !slices.IsSorted(names) || len(names) != 11 {
		t.Errorf("ManagedNames = %v", names)
	}
	// homeport's keys are build variables: a build may take every one
	for _, n := range names {
		if m, _ := buildplan.Managed(n); m.Available.BuildSees() {
			if err := envfile.CheckBuildName(n); err != nil {
				t.Errorf("%s: %v", n, err)
			}
		}
	}
}

// Laravel's is a fixed value, not made: a default added only where the app
// has none of its own, seen at runtime, and the person may set another.
func TestLaravelsDefaultsAreValues(t *testing.T) {
	got := map[string]buildplan.ManagedVar{}
	for _, m := range buildplan.ManagedVars(repo(laravel(nil)), buildplan.Settings{}) {
		got[m.Name] = m
	}
	for name, value := range map[string]string{"LOG_CHANNEL": "stderr"} {
		m, ok := got[name]
		if !ok {
			t.Errorf("%s: missing", name)
			continue
		}
		if m.Make != buildplan.MakeValue || m.Value != value || m.Available != envfile.Runtime || m.Fixed || m.Previous != "" || m.Why == "" {
			t.Errorf("%s: %+v, want the value %q at runtime, not fixed", name, m, value)
		}
	}
	// a key, a release or a URL has no value of its own; a value or a
	// reference has
	for _, n := range buildplan.ManagedNames() {
		if m, _ := buildplan.Managed(n); (m.Make == buildplan.MakeValue || m.Make == buildplan.MakeReference) != (m.Value != "") {
			t.Errorf("%s: make %q, value %q", n, m.Make, m.Value)
		}
	}
}

// Every app's APP_URL is its environment's address, which only the control
// plane knows (its primary domain, or its homeport.run name): declared
// here with no value, seen by the build and at runtime (a page prerendered
// at build names its full address: share cards), and the person may set
// another. Whatever the
// app is: Laravel, any framework, none, a static site.
func TestEveryAppsURLIsTheControlPlanes(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"Laravel":       laravel(nil),
		"a Go app":      {"go.mod": "module x\n\ngo 1.27\n"},
		"a static site": {"index.html": "<!doctype html><title>x</title>"},
		"nothing known": {"README.md": "hello"},
	} {
		var got *buildplan.ManagedVar
		for _, m := range buildplan.ManagedVars(repo(files), buildplan.Settings{}) {
			if m.Name == "APP_URL" {
				got = &m
			}
		}
		if got == nil {
			t.Errorf("%s: no APP_URL", name)
			continue
		}
		if got.Make != buildplan.MakeURL || got.Value != "" || got.Available != envfile.Build || got.Fixed || got.Previous != "" || got.Why == "" {
			t.Errorf("%s: APP_URL: %+v, want made from the URL for the build and at runtime (a page prerendered at build names its full address), not fixed", name, *got)
		}
		if strings.HasPrefix(got.Why, "Laravel") {
			t.Errorf("%s: APP_URL says %q: it is every app's", name, got.Why)
		}
	}
}

// A key homeport makes is a secret; a default or a URL is shown as it is,
// like any value a person can read.
func TestOnlyAKeyIsSecret(t *testing.T) {
	for _, n := range buildplan.ManagedNames() {
		m, _ := buildplan.Managed(n)
		if m.Secret() != (m.Make == buildplan.MakeKey) {
			t.Errorf("%s (%s): secret %v", n, m.Make, m.Secret())
		}
	}
	for n, secret := range map[string]bool{"NEXT_SERVER_ACTIONS_ENCRYPTION_KEY": true, "RSC_SIGNING_SECRET": true, "LOG_CHANNEL": false, "APP_URL": false} {
		if m, _ := buildplan.Managed(n); m.Secret() != secret {
			t.Errorf("%s: secret %v, want %v", n, m.Secret(), secret)
		}
	}
}

// Octane runs on FrankenPHP here, the only server homeport has, so an app
// served through Octane is told so: OCTANE_SERVER=frankenphp, where Octane's
// own default is roadrunner. Whether it's served through Octane is the plan's
// decision (Detect), so the variable never disagrees with the start command:
// not when Octane is switched off, nor under a start command of a person's.
func TestOctaneIsToldItRunsOnFrankenPHP(t *testing.T) {
	off, on := false, true
	octane := laravel([]string{"laravel/octane"})
	for name, c := range map[string]struct {
		files map[string]string
		s     buildplan.Settings
		want  bool
	}{
		"requires Octane":            {octane, buildplan.Settings{}, true},
		"Octane switched on":         {octane, buildplan.Settings{Octane: &on}, true},
		"Octane switched off":        {octane, buildplan.Settings{Octane: &off}, false},
		"a start command of its own": {octane, buildplan.Settings{Run: "php-server"}, false},
		"Laravel without Octane":     {laravel(nil), buildplan.Settings{}, false},
		"Octane, rsc-kit in package.json": {laravel([]string{"laravel/octane"}, "package.json", `{"scripts":{"build":"vite build"},"dependencies":{"@rsc-kit/core":"0.35.0"}}`, "bun.lock", "{}"),
			buildplan.Settings{}, true},
	} {
		var got *buildplan.ManagedVar
		for _, m := range buildplan.ManagedVars(repo(c.files), c.s) {
			if m.Name == "OCTANE_SERVER" {
				got = &m
			}
		}
		if (got != nil) != c.want {
			t.Errorf("%s: OCTANE_SERVER set %v, want %v", name, got != nil, c.want)
			continue
		}
		if got != nil && (got.Make != buildplan.MakeValue || got.Value != "frankenphp" || got.Available != envfile.Runtime || got.Secret()) {
			t.Errorf("%s: %+v", name, *got)
		}
	}
}

// A static site runs no server, so nothing homeport makes for one is set on
// it, whatever its framework: no action key, signing secret, deployment ID
// or Better Auth secret. Its address stays: its build writes full links.
func TestAStaticSiteGetsOnlyItsURL(t *testing.T) {
	const rsc = `{"scripts":{"build":"vite build"},"dependencies":{"@rsc-kit/core":"0.69.0"},"devDependencies":{"@vitejs/plugin-rsc":"0.5.41","vite":"8"}}`
	const rscLock = `{"packages":{"@vitejs/plugin-rsc":["@vitejs/plugin-rsc@0.5.41"]}}`
	const next = `{"scripts":{"build":"next build"},"dependencies":{"next":"16.4.2","react":"19","better-auth":"1.4.7"}}`
	const start = `{"scripts":{"build":"vite build"},"dependencies":{"@tanstack/react-start":"1.169.3","@vitejs/plugin-rsc":"0.5.38"},"devDependencies":{"vite":"8"}}`
	const startLock = `{"packages":{"node_modules/@vitejs/plugin-rsc":{}}}`
	const kit = `{"scripts":{"build":"vite build"},"dependencies":{"better-auth":"1.4.7"},"devDependencies":{"@sveltejs/kit":"2","@sveltejs/adapter-static":"3","vite":"8"}}`
	rscVars := []string{"APP_URL", "RSC_ACTION_ENCRYPTION_KEY", "RSC_SIGNING_SECRET", "RSC_TRUST_FORWARDED"}
	only := []string{"APP_URL"}
	for name, c := range map[string]struct {
		files map[string]string
		s     buildplan.Settings
		want  []string
	}{
		"rsc-kit, export": {js(rsc, "bun.lock", rscLock, "vite.config.ts", `export default defineConfig({ plugins: [rscKit({ sourceDir: 'src', output: "export" }), react()] })`), buildplan.Settings{}, only},
		"rsc-kit, export, in a workspace": {map[string]string{
			"package.json": `{"workspaces":["apps/*"]}`, "bun.lock": rscLock,
			"apps/web/package.json":   rsc,
			"apps/web/vite.config.ts": `export default { plugins: [rscKit({ output: 'export' })] }`,
		}, buildplan.Settings{Root: "apps/web"}, only},
		"rsc-kit, server":               {js(rsc, "bun.lock", rscLock, "vite.config.ts", `export default { plugins: [nitro({ preset: 'bun' }), rscKit()] }`), buildplan.Settings{}, rscVars},
		"rsc-kit, export commented out": {js(rsc, "bun.lock", rscLock, "vite.config.ts", "export default { plugins: [rscKit({\n  // output: 'export'\n})] }"), buildplan.Settings{}, rscVars},
		"rsc-kit, another plugin's output": {js(rsc, "bun.lock", rscLock, "vite.config.ts", `export default { plugins: [rscKit(), other({ output: 'export' })] }`),
			buildplan.Settings{}, rscVars},
		"Next.js, export": {js(next, "next.config.ts", `export default { output: "export" }`), buildplan.Settings{}, only},
		"TanStack Start, its pages served as files": {js(start, "package-lock.json", startLock, "homeport.yaml", "static: dist/client\n"),
			buildplan.Settings{}, only},
		"TanStack Start, set to static": {js(start, "package-lock.json", startLock), buildplan.Settings{Kind: buildplan.Static, Output: "dist/client"}, only},
		"SvelteKit, adapter-static":     {js(kit, "svelte.config.js", `import adapter from '@sveltejs/adapter-static'; export default { kit: { adapter: adapter() } }`), buildplan.Settings{}, only},
		"Astro, static, Better Auth":    {js(`{"scripts":{"build":"astro build"},"dependencies":{"astro":"7.4.0","better-auth":"1.4.7"}}`, "astro.config.mjs", "export default defineConfig({})"), buildplan.Settings{}, only},
	} {
		if got := managedNames(t, c.files, c.s); fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// Set to a static site in the build settings, a framework whose build has no
// server to start is built, not refused for the server it lacks.
func TestASettingSaysItsAStaticSite(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"TanStack Start without Nitro": js(`{"scripts":{"build":"vite build"},"dependencies":{"@tanstack/react-start":"1.169.3"},"devDependencies":{"vite":"8"}}`, "package-lock.json", "{}"),
		"SvelteKit, adapter-auto":      js(`{"scripts":{"build":"vite build"},"devDependencies":{"@sveltejs/kit":"2","@sveltejs/adapter-auto":"6","vite":"8"}}`, "package-lock.json", "{}"),
	} {
		p, err := buildplan.Detect(repo(files), buildplan.Settings{Kind: buildplan.Static, Output: "dist/client"})
		if err != nil || p.Kind != buildplan.Static || p.Artifact != "dist/client" || p.Run != "" || !strings.Contains(p.Command, "npm run build") {
			t.Errorf("%s: %+v %v", name, p, err)
		}
		if name == "TanStack Start without Nitro" {
			continue // srvx starts it
		}
		if _, err := buildplan.Detect(repo(files), buildplan.Settings{}); err == nil {
			t.Errorf("%s: detected as a server with nothing to start", name)
		}
	}
}
