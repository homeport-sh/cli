package buildplan_test

import (
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/homeport-sh/cli/buildplan"
)

func repo(files map[string]string) fstest.MapFS {
	m := fstest.MapFS{}
	for name, body := range files {
		m[name] = &fstest.MapFile{Data: []byte(body)}
	}
	return m
}

func detect(t *testing.T, files map[string]string, s buildplan.Settings) buildplan.Plan {
	t.Helper()
	p, err := buildplan.Detect(repo(files), s)
	if err != nil {
		t.Fatalf("detect: %v", err)
	}
	return p
}

const bunLock = "{}"

// A static site needs nothing but its own files: the framework says where the
// site lands, and the plan says it's static.
func TestStaticSitesAreDetectedFromTheirFramework(t *testing.T) {
	for name, c := range map[string]struct {
		files     map[string]string
		framework string
		output    string
	}{
		"SvelteKit adapter-static": {map[string]string{
			"package.json": `{"scripts":{"build":"vite build"},"devDependencies":{"@sveltejs/kit":"^3","@sveltejs/adapter-static":"^4","vite":"^7"}}`,
			"bun.lock":     bunLock}, "SvelteKit", "build"},
		"Astro": {map[string]string{
			"package.json":     `{"scripts":{"build":"astro build"},"dependencies":{"astro":"^5"}}`,
			"bun.lock":         bunLock,
			"astro.config.mjs": "export default defineConfig({ site: 'https://x' })\n"}, "Astro", "dist"},
		"Vite": {map[string]string{
			"package.json":      `{"scripts":{"build":"vite build"},"devDependencies":{"vite":"^7","react":"^19"}}`,
			"package-lock.json": "{}"}, "Vite", "dist"},
	} {
		p := detect(t, c.files, buildplan.Settings{})
		if p.Kind != buildplan.Static || p.Framework != c.framework || p.Artifact != c.output || p.Command == "" {
			t.Errorf("%s: %+v", name, p)
		}
	}
}

// Plain HTML: nothing to build, the folder is the site.
func TestPlainHTMLIsServedAsIs(t *testing.T) {
	p := detect(t, map[string]string{"index.html": "<h1>hi</h1>"}, buildplan.Settings{})
	if p.Kind != buildplan.Static || p.Toolchain != "none" || p.Command != "" || p.Image != "" || p.Artifact != "." {
		t.Fatalf("%+v", p)
	}
}

// An Astro or SvelteKit app that renders on a server isn't a static site.
func TestServerRenderedAppsAreNotStatic(t *testing.T) {
	p := detect(t, map[string]string{
		"package.json":    `{"scripts":{"build":"astro build"},"dependencies":{"astro":"^5","@astrojs/node":"^9"}}`,
		"bun.lock":        bunLock,
		"astro.config.ts": "export default defineConfig({ output: 'server', adapter: node() })\n",
	}, buildplan.Settings{})
	if p.Kind != buildplan.Bundle || p.Framework != "Astro" {
		t.Fatalf("astro server: %+v", p)
	}
	// an rsc-kit app builds with vite but compiles a server binary
	p = detect(t, map[string]string{"package.json": `{"devDependencies":{"vite":"^7"},"dependencies":{"@rsc-kit/core":"^0.28"}}`, "bun.lock": bunLock}, buildplan.Settings{})
	if p.Kind != buildplan.Binary {
		t.Fatalf("rsc-kit: %+v", p)
	}
}

// A guessed binary may turn out to be a site: the builder may take a site
// folder instead. Said, not set, when the output was named.
func TestAGuessedBinaryMayBeASite(t *testing.T) {
	p := detect(t, map[string]string{"package.json": `{"scripts":{"build":"x"}}`, "bun.lock": bunLock}, buildplan.Settings{})
	if p.Kind != buildplan.Binary || !p.StaticFallback {
		t.Fatalf("%+v", p)
	}
	p = detect(t, map[string]string{"go.mod": "module m\n\ngo 1.24\n"}, buildplan.Settings{Output: "bin/app"})
	if p.StaticFallback || p.Artifact != "bin/app" {
		t.Fatalf("named: %+v", p)
	}
}

// The app can live in a folder of the repository (a monorepo): everything is
// read from there, and nothing outside it.
func TestTheAppsRootDirectory(t *testing.T) {
	files := map[string]string{
		"go.mod":               "module root\n\ngo 1.24\n", // the repo's own: not the site's
		"website/package.json": `{"scripts":{"build":"vite build"},"devDependencies":{"@sveltejs/adapter-static":"^4","@sveltejs/kit":"^3"}}`,
		"website/bun.lock":     bunLock,
	}
	p := detect(t, files, buildplan.Settings{Root: "website"})
	if p.Root != "website" || p.Kind != buildplan.Static || p.Framework != "SvelteKit" || p.Toolchain != "bun" {
		t.Fatalf("%+v", p)
	}
	for _, bad := range []string{"../x", "/etc", "a/../../b", "web site", "a\\b", ".."} {
		if _, err := buildplan.Detect(repo(files), buildplan.Settings{Root: bad}); err == nil {
			t.Errorf("root %q accepted", bad)
		}
	}
	if _, err := buildplan.Detect(repo(files), buildplan.Settings{Root: "nope"}); err == nil {
		t.Error("a root that isn't there")
	}
}

// What the person sets in the UI wins over homeport.yaml, which wins over
// detection.
func TestSettingsOverrideTheFileWhichOverridesDetection(t *testing.T) {
	files := map[string]string{
		"package.json":  `{"scripts":{"build":"vite build"},"devDependencies":{"vite":"^7"}}`,
		"bun.lock":      bunLock,
		"homeport.yaml": "build:\n  command: bun run build:site\nstatic: ./public-out\n",
	}
	p := detect(t, files, buildplan.Settings{})
	if p.Command != "bun run build:site" || p.Artifact != "public-out" || p.Kind != buildplan.Static {
		t.Fatalf("file: %+v", p)
	}
	p = detect(t, files, buildplan.Settings{Command: "bun run other", Install: "bun install", Output: "out", Kind: buildplan.Static})
	if p.Command != "bun run other" || p.Install != "bun install" || p.Artifact != "out" {
		t.Fatalf("settings: %+v", p)
	}
	p = detect(t, map[string]string{"go.mod": "module m\n\ngo 1.24\n"}, buildplan.Settings{Run: "serve --port $PORT"})
	if p.Run != "serve --port $PORT" {
		t.Fatalf("run: %+v", p)
	}
	for name, s := range map[string]buildplan.Settings{
		"output escapes": {Output: "../x"}, "kind": {Kind: "docker"}, "long command": {Command: strings.Repeat("x", 2000)},
		"newline": {Install: "a\nb"},
	} {
		if _, err := buildplan.Detect(repo(files), s); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// The handful of files detection reads, so a control plane can fetch just
// those from a repository's host.
func TestTheFilesDetectionReads(t *testing.T) {
	want := map[string]bool{"package.json": false, "go.mod": false, "homeport.yaml": false, "index.html": false, "astro.config.mjs": false}
	for _, f := range buildplan.Files() {
		if _, ok := want[f]; ok {
			want[f] = true
		}
	}
	for f, seen := range want {
		if !seen {
			t.Errorf("%s not listed", f)
		}
	}
}

const rscKitPkg = `{"scripts":{"build":"rsc-kit build","compile":"rsc-kit compile"},"devDependencies":{"vite":"^8"},"dependencies":{"@rsc-kit/core":"^0.29.6"}}`

// An rsc-kit app says what it made: its build writes .output/rsc-kit.json (a
// server to compile, or a static export), which the builder reads after the
// build. Detection names no compile step and guesses no output.
func TestAnRSCKitAppIsDecidedByItsBuild(t *testing.T) {
	p := detect(t, map[string]string{"package.json": rscKitPkg, "bun.lock": bunLock}, buildplan.Settings{})
	if !p.RSCKit || p.Framework != "rsc-kit" || p.Toolchain != "bun" || p.Install != "bun install --frozen-lockfile" ||
		!strings.HasPrefix(p.Command, "bun run build && { ") || strings.Contains(strings.SplitN(p.Command, " && ", 2)[0], "compile") {
		t.Fatalf("rsc-kit: %+v", p)
	}
	// the builder reads it as rsc_kit in the plan's JSON
	if b, _ := json.Marshal(p); !strings.Contains(string(b), `"rsc_kit":true`) {
		t.Fatalf("json: %s", b)
	}
	if buildplan.RSCKitMarker != ".output/rsc-kit.json" {
		t.Fatalf("marker: %s", buildplan.RSCKitMarker)
	}
	// in a folder of the repository, too
	p = detect(t, map[string]string{"web/package.json": rscKitPkg, "web/bun.lock": bunLock}, buildplan.Settings{Root: "web"})
	if !p.RSCKit || p.Root != "web" {
		t.Fatalf("root: %+v", p)
	}
	// a person's install command keeps the build's say
	p = detect(t, map[string]string{"package.json": rscKitPkg, "bun.lock": bunLock}, buildplan.Settings{Install: "bun install"})
	if !p.RSCKit || p.Install != "bun install" {
		t.Fatalf("install: %+v", p)
	}
	// not a Bun project: as before, nothing read after the build
	p = detect(t, map[string]string{"package.json": rscKitPkg, "package-lock.json": "{}"}, buildplan.Settings{})
	if p.RSCKit || p.Kind != buildplan.Binary {
		t.Fatalf("npm: %+v", p)
	}
}

// What homeport.yaml or a person said about the build wins over the marker.
func TestSayingHowAnRSCKitAppBuildsWins(t *testing.T) {
	for name, c := range map[string]struct {
		yaml string
		s    buildplan.Settings
		kind string
	}{
		"static: dist":   {"static: dist\n", buildplan.Settings{}, buildplan.Static},
		"build.command":  {"build:\n  command: bun run compile\n  artifact: dist/app\n", buildplan.Settings{}, buildplan.Binary},
		"build.artifact": {"build:\n  artifact: dist/app\n", buildplan.Settings{}, buildplan.Binary},
		"settings kind":  {"", buildplan.Settings{Kind: buildplan.Static}, buildplan.Static},
		"settings build": {"", buildplan.Settings{Command: "bun run compile"}, buildplan.Binary},
		"settings out":   {"", buildplan.Settings{Output: "dist/app"}, buildplan.Binary},
	} {
		files := map[string]string{"package.json": rscKitPkg, "bun.lock": bunLock}
		if c.yaml != "" {
			files["homeport.yaml"] = c.yaml
		}
		p := detect(t, files, c.s)
		if p.RSCKit || p.Kind != c.kind {
			t.Errorf("%s: %+v", name, p)
		}
	}
}

// A PHP app ships as a bundle: its installed files and, at their top, the
// image's prebuilt FrankenPHP (bin) - nothing is compiled per app. It's
// served by default, from the bundle's folder: by the bundle's own config
// for FrankenPHP (.homeport/web.caddyfile: public/ on the port homeport
// gives it, and the visitor as homeport's proxy says, with nothing of the
// app's changed), in worker mode through Octane's worker when
// the app uses Octane. What homeport.yaml or a person says still wins; a
// static site runs nothing.
func TestAPHPAppShipsAsABundle(t *testing.T) {
	php := map[string]string{"composer.json": `{"require":{"laravel/framework":"^13.0"}}`, "composer.lock": "{}"}
	p := detect(t, php, buildplan.Settings{})
	if p.Kind != buildplan.Bundle || p.Artifact != ".homeport-bundle" || p.StaticFallback ||
		!strings.Contains(p.Command, " && frankenphp-bundle . .homeport-bundle && mv -T .homeport-bundle/frankenphp .homeport-bundle/bin") || p.Run != "run --config .homeport/web.caddyfile --adapter caddyfile" {
		t.Fatalf("default: %+v", p)
	}
	// on the newest PHP line's base with the static FrankenPHP and Bun 1.5.0, pinned by
	// digest, whose bundles' opcache skips timestamp checks and keeps its
	// compiled scripts across wakes; homeport's php.ini survives an app's own
	if p.Image != "ghcr.io/homeport-sh/frankenphp:8.5-1.14.3-bun1.5.0@sha256:22698d1c98720778371e7d3bd34670df4872145389d7e9dc12c45361f34b14d8" {
		t.Fatalf("image: %s", p.Image)
	}
	if b, _ := json.Marshal(p); !strings.Contains(string(b), `"kind":"bundle"`) {
		t.Fatalf("json: %s", b)
	}
	with := func(extra map[string]string) map[string]string {
		m := map[string]string{"composer.json": `{}`, "composer.lock": "{}"}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	octane := with(map[string]string{"composer.json": `{"require":{"laravel/framework":"^13.0","laravel/octane":"^2.13"}}`})
	if p := detect(t, octane, buildplan.Settings{}); p.Run != "run --config .homeport/octane.caddyfile --adapter caddyfile" {
		t.Fatalf("octane: %q", p.Run)
	}
	if p := detect(t, with(map[string]string{"homeport.yaml": "run: php-server --root public --listen :$PORT --access-log\n"}), buildplan.Settings{}); p.Run != "php-server --root public --listen :$PORT --access-log" {
		t.Fatalf("homeport.yaml: %q", p.Run)
	}
	// a run from before bundles: an embedded FrankenPHP served public/
	// without --root; from a bundle's folder that would serve the app's
	// own files, so it keeps serving public/
	if p := detect(t, php, buildplan.Settings{Run: "php-server"}); p.Run != "php-server --root public" {
		t.Errorf("bare php-server: %q", p.Run)
	}
	for _, run := range []string{"php-server --listen :$PORT", "php-server  --listen :$PORT --access-log"} {
		p := detect(t, with(map[string]string{"homeport.yaml": "run: " + run + "\n"}), buildplan.Settings{})
		if !strings.HasPrefix(p.Run, "php-server --root public ") || !strings.Contains(p.Run, "--listen :$PORT") {
			t.Errorf("%q: %q", run, p.Run)
		}
		if p := detect(t, php, buildplan.Settings{Run: run}); !strings.HasPrefix(p.Run, "php-server --root public ") {
			t.Errorf("settings %q: %q", run, p.Run)
		}
	}
	for _, run := range []string{"php-server -r web --listen :$PORT", "php-server --root=web --listen :$PORT", "php-cli artisan serve"} {
		if p := detect(t, with(map[string]string{"homeport.yaml": "run: " + run + "\n"}), buildplan.Settings{}); p.Run != run {
			t.Errorf("%q changed: %q", run, p.Run)
		}
	}
	if p := detect(t, with(map[string]string{"homeport.yaml": "build:\n  artifact: dist/app\n"}), buildplan.Settings{}); p.Command != "frankenphp-bundle . dist/app && mv -T dist/app/frankenphp dist/app/bin" || p.Artifact != "dist/app" || p.Kind != buildplan.Bundle {
		t.Fatalf("artifact: %+v", p)
	}
	if p := detect(t, php, buildplan.Settings{Run: "php-server --root public --listen :$PORT --debug"}); p.Run != "php-server --root public --listen :$PORT --debug" {
		t.Fatalf("settings: %q", p.Run)
	}
	if p := detect(t, php, buildplan.Settings{Kind: buildplan.Static, Output: "public"}); p.Run != "" || p.Kind != buildplan.Static {
		t.Fatalf("static: %+v", p)
	}
	// other toolchains' binaries run as they are
	if p := detect(t, map[string]string{"go.mod": "module m\n\ngo 1.24\n"}, buildplan.Settings{}); p.Run != "" || p.Kind != buildplan.Binary {
		t.Fatalf("go: %+v", p)
	}
}

// A Laravel app (it requires laravel/framework, as the dashboard tells) is
// built with its events cached - they don't depend on its environment or its
// path - so a wake doesn't make them: each is
// files read in a sandbox, where that's slow. Its config isn't cached: that
// holds the environment, which the app gets when it runs, and which changes
// without a build. An app that can't boot without its environment is built
// without them, as before. Other PHP apps and a build command a person set
// are left as they are.
func TestALaravelAppIsBuiltWithItsCaches(t *testing.T) {
	const caches = "{ php artisan event:cache" +
		" || echo \"homeport: built without Laravel's event cache (artisan couldn't make it here); the app runs without it\" >&2; }"
	laravel := map[string]string{"composer.json": `{"require":{"laravel/framework":"^13.0"}}`, "composer.lock": "{}"}
	p := detect(t, laravel, buildplan.Settings{})
	// (and the release runner that compiles its views after: laravel.go)
	if !strings.HasPrefix(p.Command, caches+" && frankenphp-bundle . .homeport-bundle && mv -T .homeport-bundle/frankenphp .homeport-bundle/bin && ") {
		t.Fatalf("laravel: %q", p.Command)
	}
	if strings.Contains(p.Command, "config:cache") || strings.Contains(p.Install, "artisan") {
		t.Fatalf("config is the environment's: %+v", p)
	}
	// compiled views are named by their template's absolute path, which the
	// build's isn't the release's: views cached here would never be read
	// (the release compiles them)
	if strings.Contains(p.Command, "view:cache") {
		t.Fatalf("views cached where they're never read: %q", p.Command)
	}
	// nor its routes: a cached closure keeps its file's absolute path, the
	// build's - Laravel's own /up loads its page by it, and answered 500 from
	// the release's path (the release caches them)
	if strings.Contains(p.Command, "route:cache") {
		t.Fatalf("routes cached at the build's path: %q", p.Command)
	}
	// with Octane, and wherever the bundle lands
	octane := map[string]string{"composer.json": `{"require":{"laravel/framework":"^13.0","laravel/octane":"^2.13"}}`, "composer.lock": "{}"}
	if p := detect(t, octane, buildplan.Settings{}); !strings.HasPrefix(p.Command, caches+" && frankenphp-bundle ") {
		t.Fatalf("octane: %q", p.Command)
	}
	laravel["homeport.yaml"] = "build:\n  artifact: dist/app\n"
	if p := detect(t, laravel, buildplan.Settings{}); !strings.HasPrefix(p.Command, caches+" && frankenphp-bundle . dist/app && mv -T dist/app/frankenphp dist/app/bin && mkdir -p dist/app/.homeport && ") {
		t.Fatalf("artifact: %q", p.Command)
	}
	// not Laravel: no artisan to run
	for _, c := range []string{`{}`, `{"require":{"php":"^8.3","slim/slim":"^4"}}`, `{"require-dev":{"laravel/framework":"^13.0"}}`} {
		if p := detect(t, map[string]string{"composer.json": c, "composer.lock": "{}"}, buildplan.Settings{}); strings.Contains(p.Command, "artisan") {
			t.Errorf("%s: %q", c, p.Command)
		}
	}
	// a build command someone wrote is theirs
	laravel["homeport.yaml"] = "build:\n  command: frankenphp-bundle . .homeport-bundle\n"
	if p := detect(t, laravel, buildplan.Settings{}); p.Command != "frankenphp-bundle . .homeport-bundle" {
		t.Fatalf("homeport.yaml: %q", p.Command)
	}
	delete(laravel, "homeport.yaml")
	if p := detect(t, laravel, buildplan.Settings{Command: "make bundle"}); p.Command != "make bundle" {
		t.Fatalf("settings: %q", p.Command)
	}
}

// How the app runs - its start command, its release command and its
// processes - is a person's say too: what they set wins over homeport.yaml,
// which wins over detection; what they leave empty is the file's, or none.
func TestHowItRunsIsSetOverTheFileOverDetection(t *testing.T) {
	files := map[string]string{
		"go.mod":        "module m\n\ngo 1.24\n",
		"homeport.yaml": "run: serve --port $PORT\nrelease: migrate\nprocesses:\n  worker: work --queue default\n",
	}
	p := detect(t, files, buildplan.Settings{})
	if p.Run != "serve --port $PORT" || p.Release.String() != "migrate" || len(p.Processes) != 1 || p.Processes[0].Name != "worker" {
		t.Fatalf("file: %+v", p)
	}
	p = detect(t, files, buildplan.Settings{Release: buildplan.One("migrate --force"), Processes: []buildplan.Process{
		{Name: "scheduler", Run: "schedule:work"}, {Name: "mailer", Run: "queue:work --queue mail"}}})
	if p.Run != "serve --port $PORT" || p.Release.String() != "migrate --force" {
		t.Fatalf("settings: %+v", p)
	}
	// the person's processes are the app's: the file's are replaced, not added to
	if len(p.Processes) != 2 || p.Processes[0].Name != "mailer" || p.Processes[1].Name != "scheduler" {
		t.Fatalf("processes: %+v", p.Processes)
	}
	// none anywhere: none
	if p := detect(t, map[string]string{"go.mod": "module m\n\ngo 1.24\n"}, buildplan.Settings{}); p.Release.String() != "" || p.Processes != nil {
		t.Fatalf("detected: %+v", p)
	}
}

// One deploy's settings ("use once") win over the app's saved ones, field by
// field: what it leaves empty is the saved settings'.
func TestOneDeploysSettingsWinOverTheSavedOnes(t *testing.T) {
	off, on := false, true
	saved := buildplan.Settings{Root: "web", Command: "bun run build", Run: "serve", Release: buildplan.One("migrate"), Octane: &on,
		Processes: []buildplan.Process{{Name: "worker", Run: "work"}}}
	got := saved.With(buildplan.Settings{Run: "serve --debug", Octane: &off})
	if got.Run != "serve --debug" || got.Release.String() != "migrate" || got.Command != "bun run build" || got.Root != "web" ||
		got.Octane == nil || *got.Octane || len(got.Processes) != 1 {
		t.Fatalf("with: %+v", got)
	}
	got = saved.With(buildplan.Settings{Processes: []buildplan.Process{{Name: "mailer", Run: "mail"}}})
	if len(got.Processes) != 1 || got.Processes[0].Name != "mailer" || got.Octane == nil || !*got.Octane {
		t.Fatalf("processes: %+v", got)
	}
	if len(saved.Processes) != 1 || saved.Processes[0].Name != "worker" {
		t.Fatalf("saved changed: %+v", saved)
	}
	if !(buildplan.Settings{}).IsZero() || saved.IsZero() || (buildplan.Settings{Octane: &off}).IsZero() {
		t.Fatal("IsZero")
	}
}

// Laravel Octane is served when the app requires laravel/octane - unless a
// person turned it off; turned on, it needs the package (its worker comes
// from it). A start command wins over either.
func TestOctaneIsDetectedAndCanBeTurnedOff(t *testing.T) {
	off, on := false, true
	octane := map[string]string{"composer.json": `{"require":{"laravel/framework":"^13.0","laravel/octane":"^2.13"}}`, "composer.lock": "{}"}
	plain := map[string]string{"composer.json": `{"require":{"laravel/framework":"^13.0"}}`, "composer.lock": "{}"}
	if p := detect(t, octane, buildplan.Settings{}); p.Run != buildplan.PHPOctaneRun || !p.Octane || !p.OctaneAvailable {
		t.Fatalf("detected: %+v", p)
	}
	if p := detect(t, octane, buildplan.Settings{Octane: &off}); p.Run != buildplan.PHPRun || p.Octane || !p.OctaneAvailable {
		t.Fatalf("off: %+v", p)
	}
	if p := detect(t, octane, buildplan.Settings{Octane: &on, Run: "php-server --root public --listen :$PORT --debug"}); p.Octane || !strings.HasSuffix(p.Run, "--debug") {
		t.Fatalf("a start command wins: %+v", p)
	}
	if p := detect(t, plain, buildplan.Settings{}); p.Run != buildplan.PHPRun || p.Octane || p.OctaneAvailable {
		t.Fatalf("plain: %+v", p)
	}
	if _, err := buildplan.Detect(repo(plain), buildplan.Settings{Octane: &on}); err == nil || !strings.Contains(err.Error(), "laravel/octane") {
		t.Fatalf("on without the package: %v", err)
	}
	if _, err := buildplan.Detect(repo(map[string]string{"go.mod": "module m\n\ngo 1.24\n"}), buildplan.Settings{Octane: &on}); err == nil || !strings.Contains(err.Error(), "Laravel") {
		t.Fatalf("on for Go: %v", err)
	}
	// off means nothing to an app that isn't PHP
	if p := detect(t, map[string]string{"go.mod": "module m\n\ngo 1.24\n"}, buildplan.Settings{Octane: &off}); p.Octane || p.Run != "" {
		t.Fatalf("off for Go: %+v", p)
	}
}

// How an app runs is exec'd in its sandbox without a shell, so settings are
// checked by the sandbox's rules before anything is planned: run may name
// only $PORT and $HOST; a release and each process are args to ./bin with no
// variables; at most four processes, named, never web or release.
func TestHowItRunsIsCheckedByTheSandboxsRules(t *testing.T) {
	ok := buildplan.Settings{Run: "serve --addr ${HOST}:$PORT", Release: buildplan.One("php-cli artisan migrate --force"),
		Processes: []buildplan.Process{{Name: "worker", Run: "php-cli artisan queue:work"}}}
	if err := ok.Check(); err != nil {
		t.Fatalf("ok: %v", err)
	}
	five := make([]buildplan.Process, 5)
	for i := range five {
		five[i] = buildplan.Process{Name: "p" + string(rune('a'+i)), Run: "x"}
	}
	for name, c := range map[string]struct {
		s    buildplan.Settings
		says string
	}{
		"run with a shell":         {buildplan.Settings{Run: "serve; rm -rf /"}, "run"},
		"run with a variable":      {buildplan.Settings{Run: "serve $SECRET"}, "$PORT"},
		"run with a newline":       {buildplan.Settings{Run: "serve\nrm"}, "control characters"},
		"release with &&":          {buildplan.Settings{Release: buildplan.One("migrate && seed")}, "release"},
		"release with a pipe":      {buildplan.Settings{Release: buildplan.One("migrate | tee")}, "release"},
		"release with a variable":  {buildplan.Settings{Release: buildplan.One("migrate $DB")}, "release"},
		"release with a newline":   {buildplan.Settings{Release: buildplan.One("migrate\nseed")}, "release"},
		"release through ./bin":    {buildplan.Settings{Release: buildplan.One("./bin migrate")}, "write `migrate`"},
		"release too long":         {buildplan.Settings{Release: buildplan.One(strings.Repeat("x", 1001))}, "1000"},
		"process named web":        {buildplan.Settings{Processes: []buildplan.Process{{Name: "web", Run: "x"}}}, "not web, release or job"},
		"process named job":        {buildplan.Settings{Processes: []buildplan.Process{{Name: "job", Run: "x"}}}, "not web, release or job"},
		"process named release":    {buildplan.Settings{Processes: []buildplan.Process{{Name: "release", Run: "x"}}}, "not web, release or job"},
		"process named in caps":    {buildplan.Settings{Processes: []buildplan.Process{{Name: "Worker", Run: "x"}}}, "lowercase"},
		"process name too long":    {buildplan.Settings{Processes: []buildplan.Process{{Name: strings.Repeat("a", 16), Run: "x"}}}, "max 15"},
		"process twice":            {buildplan.Settings{Processes: []buildplan.Process{{Name: "worker", Run: "x"}, {Name: "worker", Run: "y"}}}, "twice"},
		"process with no command":  {buildplan.Settings{Processes: []buildplan.Process{{Name: "worker"}}}, "command"},
		"process with a shell":     {buildplan.Settings{Processes: []buildplan.Process{{Name: "worker", Run: "work; rm -rf /"}}}, "without a shell"},
		"process with a backtick":  {buildplan.Settings{Processes: []buildplan.Process{{Name: "worker", Run: "work `id`"}}}, "without a shell"},
		"process with a newline":   {buildplan.Settings{Processes: []buildplan.Process{{Name: "worker", Run: "work\nrm"}}}, "control characters"},
		"process command too long": {buildplan.Settings{Processes: []buildplan.Process{{Name: "worker", Run: strings.Repeat("x", 1001)}}}, "1000"},
		"five processes":           {buildplan.Settings{Processes: five}, "at most 4"},
	} {
		err := c.s.Check()
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v (want it to say %q)", name, err, c.says)
		}
		if _, derr := buildplan.Detect(repo(map[string]string{"go.mod": "module m\n\ngo 1.24\n"}), c.s); derr == nil {
			t.Errorf("%s: planned", name)
		}
	}
}

// The Octane switch is the person's say, so it wins over homeport.yaml's run;
// a start command they set wins over the switch.
func TestTheOctaneSwitchWinsOverTheFilesRun(t *testing.T) {
	off, on := false, true
	files := map[string]string{"composer.json": `{"require":{"laravel/octane":"^2.13"}}`, "composer.lock": "{}",
		"homeport.yaml": "run: php-server --root public --listen :$PORT --access-log\n"}
	if p := detect(t, files, buildplan.Settings{}); p.Octane || !strings.HasSuffix(p.Run, "--access-log") {
		t.Fatalf("the file's run: %+v", p)
	}
	if p := detect(t, files, buildplan.Settings{Octane: &on}); !p.Octane || p.Run != buildplan.PHPOctaneRun {
		t.Fatalf("on: %+v", p)
	}
	if p := detect(t, files, buildplan.Settings{Octane: &off}); p.Octane || !strings.HasSuffix(p.Run, "--access-log") {
		t.Fatalf("off keeps the file's run: %+v", p)
	}
	files["homeport.yaml"] = "run: " + buildplan.PHPOctaneRun + "\n"
	if p := detect(t, files, buildplan.Settings{Octane: &off}); p.Octane || p.Run != buildplan.PHPRun {
		t.Fatalf("off over the file's Octane run: %+v", p)
	}
}

// Nothing in settings holds a control character - DEL included: none is
// ever meant, and the builder's jq would write one larger than Go counts it.
func TestSettingsHoldNoControlCharacters(t *testing.T) {
	for name, s := range map[string]buildplan.Settings{
		"install DEL":  {Install: "bun install\x7f"},
		"command tab":  {Command: "bun\trun build"},
		"command ESC":  {Command: "bun run build\x1b[31m"},
		"output DEL":   {Output: "dist\x7f"},
		"kind NUL":     {Kind: "static\x00"},
		"run DEL":      {Run: "serve\x7f"},
		"release BEL":  {Release: buildplan.One("migrate\x07")},
		"process name": {Processes: []buildplan.Process{{Name: "work\x7f", Run: "x"}}},
		"process run":  {Processes: []buildplan.Process{{Name: "worker", Run: "x\x7f"}}},
		"bad utf-8":    {Command: "bun run \xff"},
	} {
		err := s.Check()
		if err == nil || !strings.Contains(err.Error(), "control character") && !strings.Contains(err.Error(), "UTF-8") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := (buildplan.Settings{Command: "bun run build && echo é"}).Check(); err != nil {
		t.Fatalf("plain text: %v", err)
	}
}

// PHP runs on the newest line homeport runs (each in security support, on
// its own FrankenPHP base) that composer.json's require.php and every
// package composer.lock installs (not its dev ones: the build installs
// --no-dev) allow - read as Composer reads a constraint: ^ ~ * ranges, ||
// or |, and , or a space between. Nothing allows one: refused at detection,
// before any build, naming what asked and which PHP runs. A constraint this
// can't read is left to the build's composer check-platform-reqs.
func TestPHPRunsTheNewestLineTheAppAllows(t *testing.T) {
	newest, lines := buildplan.PHPVersions[len(buildplan.PHPVersions)-1], buildplan.PHPVersions
	if len(lines) < 2 {
		t.Fatalf("PHP lines: %v", lines)
	}
	lineOf := func(p buildplan.Plan) string {
		tag, _, _ := strings.Cut(strings.TrimPrefix(p.Image, "ghcr.io/homeport-sh/frankenphp:"), "-")
		return tag
	}
	lock := func(pkgs ...string) string {
		return `{"packages":[` + strings.Join(pkgs, ",") + `],"packages-dev":[{"name":"dev/tool","require":{"php":"~8.3.0"}}]}`
	}
	pkg := func(name, php string) string { return `{"name":"` + name + `","require":{"php":"` + php + `"}}` }
	app := func(php, lk string) map[string]string {
		req := `"laravel/framework":"^13.0"`
		if php != "" {
			req = `"php":"` + php + `",` + req
		}
		return map[string]string{"composer.json": `{"require":{` + req + `}}`, "composer.lock": lk}
	}
	for _, c := range []struct{ php, lock, want string }{
		{"", "{}", newest},
		{"^8.2", "{}", newest},
		{">=8.1", lock(pkg("brick/math", "^8.2")), newest},
		{"*", "{}", newest},
		{"banana", "{}", newest},
		{"^8.2", lock(pkg("moneyphp/money", "~8.1.0 || ~8.2.0 || ~8.3.0 || ~8.4.0")), "8.4"},
		{"~8.4.0", "{}", "8.4"},
		{"8.4.*", "{}", "8.4"},
		{">=8.2 <8.5", "{}", "8.4"},
		{"^8.2,<8.5", "{}", "8.4"},
		{"8.3.*", "{}", "8.3"},
		{"^8.2", lock(pkg("a/b", "<8.5"), pkg("c/d", ">=8.3 <8.4")), "8.3"},
	} {
		p, err := buildplan.Detect(repo(app(c.php, c.lock)), buildplan.Settings{})
		if err != nil || p.Toolchain != "php" || lineOf(p) != c.want {
			t.Errorf("%q, lock %s: image %s, %v; want PHP %s", c.php, c.lock, p.Image, err, c.want)
		}
		if c.want != newest && !strings.Contains(p.RuntimeReason, "PHP "+c.want) {
			t.Errorf("%q: why %q", c.php, p.RuntimeReason)
		}
	}
	runs := "homeport runs PHP " + strings.Join(lines[:len(lines)-1], ", ") + " or " + newest
	for _, c := range []struct{ php, lock, what string }{
		{"^7.4", "{}", `composer.json requires PHP "^7.4"`},
		{"~7.4", "{}", `composer.json requires PHP "~7.4"`},
		{"^9.0", "{}", `composer.json requires PHP "^9.0"`},
		{"8.2.*", "{}", `composer.json requires PHP "8.2.*"`},
		{"8.4.12", "{}", `composer.json requires PHP "8.4.12"`},
		{"^8.2", lock(pkg("old/lib", "~8.1.0 || ~8.2.0")), `composer.lock's old/lib requires PHP "~8.1.0 || ~8.2.0"`},
		{"~8.4.0", lock(pkg("a/b", ">=8.5")), "composer.json and composer.lock allow no one PHP"},
	} {
		_, err := buildplan.Detect(repo(app(c.php, c.lock)), buildplan.Settings{})
		if err == nil || !strings.Contains(err.Error(), c.what) || !strings.Contains(err.Error(), runs) {
			t.Errorf("%q, lock %s: %v; want %q and %q", c.php, c.lock, err, c.what, runs)
		}
	}
}

// Build is the app's own build, apart from what homeport adds to make the
// bundle (Command is both): empty when the app has no build step of its
// own, so a person is shown theirs and not homeport's bundling.
func TestBuildIsTheAppsOwn(t *testing.T) {
	express := js(`{"scripts":{"start":"node server.js"},"dependencies":{"express":"^5"}}`)
	p := detect(t, express, buildplan.Settings{})
	if p.Build != "" || p.Command == "" {
		t.Errorf("express, no build script: build %q, command %q", p.Build, p.Command)
	}
	built := js(`{"scripts":{"build":"tsc","start":"node dist/server.js"},"dependencies":{"express":"^5"},"devDependencies":{"typescript":"^5"}}`)
	p = detect(t, built, buildplan.Settings{})
	if p.Build != "npm run build" || !strings.HasPrefix(p.Command, p.Build+" && ") {
		t.Errorf("express with a build script: build %q, command %q", p.Build, p.Command)
	}
	p = detect(t, express, buildplan.Settings{Command: "make server"})
	if p.Build != "make server" || !strings.HasPrefix(p.Command, "make server && ") {
		t.Errorf("a build someone set: build %q, command %q", p.Build, p.Command)
	}
	// a Go binary's build is the app's: it compiles it
	p = detect(t, map[string]string{"go.mod": "module x\n\ngo 1.25\n"}, buildplan.Settings{})
	if p.Build == "" || p.Build != p.Command {
		t.Errorf("go: build %q, command %q", p.Build, p.Command)
	}
	// a PHP app's bundling and caches are homeport's; its assets build in install
	p = detect(t, map[string]string{"composer.json": `{"require":{"laravel/framework":"^13.0"}}`, "composer.lock": "{}"}, buildplan.Settings{})
	if p.Build != "" || p.Command == "" {
		t.Errorf("php: build %q, command %q", p.Build, p.Command)
	}
	if b, _ := json.Marshal(detect(t, built, buildplan.Settings{})); !strings.Contains(string(b), `"build":"npm run build"`) {
		t.Errorf("json: %s", b)
	}
}

// A Go program in a folder of its repository's module (one go.mod at the
// top, a command in cmd/x): it's Go, built in its folder, at the module's
// Go version. The control plane fetches go.mod above the app's folder.
func TestAGoProgramInAFolderOfItsModule(t *testing.T) {
	files := map[string]string{
		"go.mod":                       "module m\n\ngo 1.26\n\ntoolchain go1.27.3\n",
		"ci/runner/controller/main.go": "package main\n",
	}
	p := detect(t, files, buildplan.Settings{Root: "ci/runner/controller"})
	if p.Toolchain != "go" || p.Image != "golang:1.27.3" || p.Root != "ci/runner/controller" || !strings.HasSuffix(p.Command, " .") {
		t.Fatalf("%+v", p)
	}
	// the nearest module: a nested go.mod wins over the top's
	files["ci/go.mod"] = "module ci\n\ngo 1.25\n"
	if p = detect(t, files, buildplan.Settings{Root: "ci/runner/controller"}); p.Image != "golang:1.25" {
		t.Fatalf("nearest: %+v", p)
	}
	// anything the folder says itself still wins
	files["ci/runner/controller/index.html"] = "<p>hi</p>"
	if p = detect(t, files, buildplan.Settings{Root: "ci/runner/controller"}); p.Toolchain != "none" {
		t.Fatalf("own files: %+v", p)
	}
	// no module above: still can't tell
	if _, err := buildplan.Detect(repo(map[string]string{"x/main.go": "package main\n"}), buildplan.Settings{Root: "x"}); err == nil {
		t.Fatal("no go.mod anywhere")
	}
	found := false
	for _, f := range buildplan.WorkspaceFiles() {
		found = found || f == "go.mod"
	}
	if !found {
		t.Fatal("WorkspaceFiles doesn't fetch go.mod above the app")
	}
}

// Homeport sizes each process itself, at the app's memory, which follows
// the app (zero knobs, 2026-11-17): homeport.yaml's processes.<name>.memory
// and .cpu are refused, saying so, never taken.
func TestAProcessSizeInHomeportYamlIsRefused(t *testing.T) {
	for _, body := range []string{
		"processes:\n  worker:\n    run: work\n    memory: 256M\n",
		"processes:\n  worker:\n    run: work\n    cpu: 50%\n",
	} {
		_, err := buildplan.Detect(repo(map[string]string{"go.mod": "module x\n\ngo 1.22\n", "main.go": "package main\n", "homeport.yaml": body}), buildplan.Settings{})
		if err == nil || !strings.Contains(err.Error(), `homeport.yaml: process "worker"`) || !strings.Contains(err.Error(), "homeport sizes each process itself") {
			t.Errorf("%q: %v", body, err)
		}
	}
	p := detect(t, map[string]string{"go.mod": "module x\n\ngo 1.22\n", "main.go": "package main\n",
		"homeport.yaml": "processes:\n  worker:\n    run: work\n    stop_grace: 10m\n"}, buildplan.Settings{})
	if len(p.Processes) != 1 || p.Processes[0].Run != "work" || p.Processes[0].StopGrace != "10m" {
		t.Errorf("a process without a size: %+v", p.Processes)
	}
}
