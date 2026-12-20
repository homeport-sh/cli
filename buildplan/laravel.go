package buildplan

import (
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/homeport-sh/cli/supervise"
)

// Laravel's own servers, beside the web.
//
// Inertia's server-side rendering: a Laravel app that requires
// inertiajs/inertia-laravel and has an SSR build (package.json's build:ssr,
// or an ssr entry in the Vite config) builds its SSR bundle too, and runs
// Inertia's SSR renderer in the web's own sandbox: PHP reaches it at
// Inertia's default, 127.0.0.1:13714, as it would locally. The renderer is
// one of three things, by the JavaScript app's rule:
//
//   - the binary the project's own SSR build compiles (bun build --compile):
//     it runs as it is, and no runtime ships - compiled for the sandbox's
//     Linux (glibc), as the same command with a --target, when the command
//     names none (the build image is Alpine's musl);
//   - else the SSR bundle, made one file with the packages it imports (no
//     node_modules ships), on Node or Bun, the pinned official binary,
//     checked, chosen as a JavaScript app's runtime is.
//
// homeportd runs the web through .homeport/wrap when the bundle has one:
// homeport's supervisor (the supervise package), which starts
// each command in .homeport/beside, then the web; starts one that exits
// again; passes a stop to each; and exits as the web does. So the renderer
// starts, sleeps, wakes and stops with the web, one beside each copy.
//
// Laravel Reverb (laravel/reverb) runs as a process of its own, reverb, on
// the port homeportd gives it: homeportd sends the app's WebSocket and
// signed API requests (/app/…, /apps/…) to it.

// ReverbRun is how the reverb process runs: Reverb's server on the process's
// own port, on every address of its sandbox (homeportd substitutes $HOST and
// $PORT).
const ReverbRun = "php-cli artisan reverb:start --host=$HOST --port=$PORT"

// ssrMemoryNote: the renderer runs in the app's memory.
const ssrMemoryNote = "Inertia's SSR renderer runs in the app's memory, beside the web: about 60-70 MB for a small app, more as its pages grow"

// SSRInertia is Plan.SSR for Inertia's server-side rendering.
const SSRInertia = "inertia"

// what homeportd runs the web through, when the bundle has it
const wrapFile = ".homeport/wrap"

// SuperviseFile is where the builder puts homeport's supervisor in a bundle
// whose plan says Supervise: the CLI that made the plan, run as
// `.homeport/supervise supervise`.
const SuperviseFile = ".homeport/supervise"

// A Laravel app's views are compiled by its release command, once a deploy:
// homeportd runs it in the sandbox the release serves from, at the path it
// serves from - Blade names a compiled view by its template's absolute path
// (view.relative_hash is off by default, and only config sets it), so views
// compiled at build, at another path, would never be read. The release runs
// .homeport/release.php, which runs the app's own release command first,
// then artisan view:cache into storage/framework/views, the release's own,
// and artisan route:cache (a cached route closure keeps its file's path).
const (
	releasePHPF   = ".homeport/release.php"
	releaseRunner = "php-cli " + releasePHPF + " ./bin"
)

//go:embed embed/release.php
var releasePHP string

// laravel adds what a Laravel app's bundle needs to a PHP app's (php.go):
// its fingerprinted assets kept for the next release; and when homeport's
// build makes the bundle (bundling), Inertia's SSR (ssr) built beside it,
// and Laravel's caches, its views compiled as each release runs, and its
// queue's runner.
func (r reader) laravel(p *Plan, cfg fileConfig, s Settings, bundling, ssr bool) error {
	p.Assets = r.laravelAssets()
	if !bundling {
		return nil // homeport.yaml's build command makes the bundle
	}
	if ssr {
		x, err := r.ssrFor(cfg, s)
		if err != nil {
			return fmt.Errorf("Inertia's SSR: %w", err)
		}
		p.SSR, p.Runtime, p.RuntimeVersion, p.RuntimeReason, p.Supervise = SSRInertia, x.rt, x.version, x.why, true
		p.Warnings = append(p.Warnings, ssrMemoryNote)
		p.Command = join(p.Command, ssrAssemble(p.Artifact, x))
	}
	if r.requires("laravel/framework") {
		p.Command = LaravelCaches + " && " + join(p.Command, releaseViewCache(p.Artifact), queueRunner(p.Artifact))
		p.laravelViews = true
	}
	return nil
}

// releaseViewCache puts the release runner in the bundle b.
func releaseViewCache(b string) string {
	return join("mkdir -p "+b+"/.homeport",
		"printf '%s' '"+base64.StdEncoding.EncodeToString([]byte(releasePHP))+"' | base64 -d > "+b+"/"+releasePHPF)
}

// cacheViewsOnRelease has the plan's last release command run through the
// runner, the app's own after it - the views cached once, after every
// command has run - unless that won't fit, when it runs as it is and the
// plan says why the views aren't cached. None is the runner alone. Commands
// the sandbox can't run (./bin in front, a shell's &&) are left as they
// are, for the check that refuses them, saying why: wrapped, one would
// pass and fail at deploy.
func cacheViewsOnRelease(p *Plan) {
	if CheckReleases(p.Release) != nil {
		return
	}
	release := strings.TrimSpace(releaseRunner + " " + p.Release.Last())
	if len(release) > maxCommandSz {
		p.Warnings = append(p.Warnings, fmt.Sprintf("Laravel's views aren't compiled on release: the release command is too long to run beside it (at most %d characters)", maxCommandSz-len(releaseRunner)-1))
		return
	}
	if len(p.Release) == 0 {
		p.Release = Commands{release}
		return
	}
	p.Release = append(slices.Clone(p.Release[:len(p.Release)-1]), release)
}

// an SSR entry for laravel-vite-plugin in the Vite config: ssr: '…' or [ … ]
var viteSSRRe = regexp.MustCompile(`\bssr\s*:\s*['"\x60\[]`)

// inertiaSSR says whether the app renders Inertia pages on the server: it
// requires inertia-laravel and builds an SSR bundle.
func (r reader) inertiaSSR() bool {
	if !r.requires("inertiajs/inertia-laravel") || !r.exists("package.json") {
		return false
	}
	if r.hasScript("build:ssr") {
		return true
	}
	for _, f := range svelteConfigs[1:] { // the Vite configs
		if b, err := r.read(f); err == nil && viteSSRRe.Match(b) {
			return true
		}
	}
	return false
}

// startSSR matches a composer script that starts Inertia's SSR server, and
// the runtime it names
var startSSRRe = regexp.MustCompile(`inertia:start-ssr\b[^"']*--runtime[= ](bun|node)\b`)

// ssrRuntime is the SSR server's runtime and why, by a JavaScript app's
// rules: the build settings or homeport.yaml, engines, a version file, what
// the project's own SSR command runs; then, for the SSR server alone, a Bun
// lockfile; else Node. Its version is the project's, from the pinned ones.
func (r reader) ssrRuntime(cfg fileConfig, s Settings) (rt, version, why string, err error) {
	set, from := s.Runtime, "the build settings"
	if set == "" && cfg.Runtime != "" {
		set, from = cfg.Runtime, ConfigFile
	}
	pkg := r.pkg()
	// what the project runs its SSR server with: a package.json script that
	// runs the SSR bundle, else a composer script's inertia:start-ssr
	var st start
	stErr := errors.New("no SSR command")
	stFrom := ""
	for _, name := range slices.Sorted(maps.Keys(pkg.Scripts)) {
		if strings.Contains(pkg.Scripts[name], "bootstrap/ssr/") {
			if x, e := parseStart(pkg.Scripts, name, 0); e == nil && x.runtime != "" {
				st, stErr, stFrom = x, nil, name+" script"
				break
			}
		}
	}
	if stErr != nil {
		if cmd, rtc := r.composerStartSSR(); rtc != "" {
			st, stErr, stFrom = start{runtime: rtc, says: cmd}, nil, "composer script"
		}
	}
	rt, why = r.runtimeFor(pkg, nil, st, stErr, stFrom, set, from)
	if set == "" && why == defaultRuntimeWhy && (r.exists("bun.lock") || r.exists("bun.lockb")) {
		lock := "bun.lock"
		if !r.exists(lock) {
			lock = "bun.lockb"
		}
		rt, why = "bun", "nothing else says, and its lockfile is Bun's ("+lock+")"
	}
	if rt == "bun" {
		if err := r.bunVersion(pkg); err != nil {
			return "", "", "", err
		}
		return rt, BunVersion, why, nil
	}
	v, vwhy, err := r.nodeVersion(pkg)
	if err != nil {
		return "", "", "", err
	}
	if vwhy != "" {
		why += "; " + vwhy
	}
	return rt, v, why, nil
}

// composerStartSSR: a composer script that runs inertia:start-ssr with a
// runtime, and that runtime
func (r reader) composerStartSSR() (string, string) {
	b, err := r.read("composer.json")
	if err != nil {
		return "", ""
	}
	var c struct {
		Scripts map[string]json.RawMessage `json:"scripts"`
	}
	if json.Unmarshal(b, &c) != nil {
		return "", ""
	}
	for _, name := range slices.Sorted(maps.Keys(c.Scripts)) {
		var lines []string
		var one string
		if json.Unmarshal(c.Scripts[name], &one) == nil {
			lines = []string{one}
		} else {
			_ = json.Unmarshal(c.Scripts[name], &lines)
		}
		for _, l := range lines {
			if m := startSSRRe.FindStringSubmatch(l); m != nil {
				return "inertia:start-ssr --runtime=" + m[1], m[1]
			}
		}
	}
	return "", ""
}

// glibcBun is where a compiled renderer's build puts the pinned glibc Bun it
// compiles on; targetRe a bun build's --target.
const glibcBun = "/tmp/homeport/bun-glibc"

var targetRe = regexp.MustCompile(`--target[= ]\S+`)

// ssr is how an app's SSR renderer runs: compiled (the binary at out, made
// by compile, for the sandbox's Linux), or the bundle on rt at version.
type ssr struct {
	rt, version, why string
	compile, out     string
}

// compileStep is the bun build --compile command package.json's script
// runs - itself, or in a script it runs - or "".
func (r reader) compileStep(script string) string {
	scripts := r.pkg().Scripts
	var find func(name string, depth int) string
	find = func(name string, depth int) string {
		if depth > 4 {
			return ""
		}
		for _, seg := range strings.Split(scripts[name], "&&") {
			seg = strings.TrimSpace(seg)
			f := strings.Fields(seg)
			switch {
			case len(f) >= 2 && f[0] == "bun" && f[1] == "build" && slices.Contains(f, "--compile"):
				return seg
			case len(f) == 3 && f[1] == "run" && slices.Contains([]string{"npm", "bun", "pnpm", "yarn"}, f[0]) && scripts[f[2]] != "":
				if c := find(f[2], depth+1); c != "" {
					return c
				}
			case len(f) == 2 && (f[0] == "pnpm" || f[0] == "yarn") && scripts[f[1]] != "":
				if c := find(f[1], depth+1); c != "" {
					return c
				}
			}
		}
		return ""
	}
	return find(script, 0)
}

// ssrCompiled: the project's own SSR build compiles the SSR bundle - a
// bun build --compile in build:ssr, or in a script it runs - and the binary
// it makes.
func (r reader) ssrCompiled() (cmd, out string, err error) {
	cmd = r.compileStep("build:ssr")
	if cmd == "" {
		return "", "", nil
	}
	out = compiledName(cmd)
	if !relPath(out) {
		return "", "", fmt.Errorf("its SSR build compiles to %q, which isn't a file in the app's folder", out)
	}
	return cmd, clean(out), nil
}

// ssrFor decides how the SSR renderer runs: the project's compiled binary,
// else the bundle on the runtime the project's signals choose.
func (r reader) ssrFor(cfg fileConfig, s Settings) (ssr, error) {
	cmd, out, err := r.ssrCompiled()
	if err != nil {
		return ssr{}, err
	}
	if cmd != "" {
		if err := r.bunVersion(r.pkg()); err != nil {
			return ssr{}, err
		}
		// the build image's Bun is musl's, and a compile there makes a
		// musl binary whatever --target says: run it again for this build's
		// arch on the pinned glibc Bun, which the sandbox can run
		again, musl := glibcCompile(cmd)
		if musl != "" {
			return ssr{}, fmt.Errorf("its SSR build compiles for %s, which the sandbox can't run: compile for bun-linux-x64 or bun-linux-arm64 (glibc), or drop --target", musl)
		}
		x := ssr{rt: "bun", version: BunVersion, out: out, compile: again,
			why: "its SSR build compiles the renderer (" + cmd + "): that binary runs, and no runtime ships"}
		return x, nil
	}
	rt, v, why, err := r.ssrRuntime(cfg, s)
	return ssr{rt: rt, version: v, why: why}, err
}

// ssrAssemble puts Inertia's SSR renderer in the bundle b, beside the web:
// what runs (the compiled binary, or the SSR bundle as one file at
// bootstrap/ssr/ssr.mjs - where Inertia finds it, the only file there - and
// the runtime, checked), what runs beside the web and .homeport/wrap.
func ssrAssemble(b string, x ssr) string {
	var steps, run []string // run: with an SSR bundle
	// sized to the app's memory: the supervisor fills in %heap% (a quarter
	// of HOMEPORT_MEMORY_MB) and %heapbytes%. Node's heap is capped there;
	// Bun's (--smol, the JSC RAM size) is tuned to collect sooner, not capped
	beside := "BUN_JSC_forceRAMSize=%heapbytes% " + x.out
	if x.out != "" {
		steps = append(glibcBunSteps(), x.compile)
		steps = append(steps,
			`{ [ -f `+x.out+` ] || { echo 'homeport: the SSR build made no `+x.out+`' >&2; exit 1; }; }`,
			"mkdir -p "+path.Dir(b+"/"+x.out)+" "+b+"/.homeport",
			"cp "+x.out+" "+b+"/"+x.out, "chmod 755 "+b+"/"+x.out)
	} else {
		bin := ".homeport/" + x.rt
		beside = bin + " --smol bootstrap/ssr/ssr.mjs"
		if x.rt == "node" {
			// its compile cache in the release's writable folder (boot.mjs)
			beside = bin + " --max-old-space-size=%heap% --import ./" + bootFile + " bootstrap/ssr/ssr.mjs"
		}
		run = append(run,
			// its packages in it: the bundle ships no node_modules
			"rm -rf "+b+"/bootstrap/ssr && mkdir -p "+b+"/bootstrap/ssr "+b+"/.homeport",
			`bun build "./$s" --target=node --format=esm --outfile=`+b+"/bootstrap/ssr/ssr.mjs")
		if x.rt == "bun" {
			run = append(run,
				"case $(uname -m) in x86_64) a=x64 ;; aarch64) a=aarch64 ;; *) echo \"homeport: no Bun for $(uname -m)\" >&2; exit 1 ;; esac",
				"curl -fsSL https://registry.npmjs.org/@oven/bun-linux-$a/-/bun-linux-$a-"+BunVersion+".tgz | tar -xzO package/bin/bun > "+b+"/"+bin,
				"chmod 755 "+b+"/"+bin, checkSum(b+"/"+bin, bunSum, "Bun"))
		} else {
			run = append(run,
				"case $(uname -m) in x86_64) a=x64 ;; aarch64) a=arm64 ;; *) echo \"homeport: no Node for $(uname -m)\" >&2; exit 1 ;; esac",
				"curl -fsSL https://nodejs.org/dist/v"+x.version+"/node-v"+x.version+"-linux-$a.tar.gz | tar -xzO node-v"+x.version+"-linux-$a/bin/node > "+b+"/"+bin,
				"chmod 755 "+b+"/"+bin, checkSum(b+"/"+bin, nodeSum(x.version), "Node"),
				"printf '%s' '"+boot(nil)+"' > "+b+"/"+bootFile,
				"mkdir -p "+b+"/"+CacheDir+" && echo "+CacheDir+" >> "+b+"/.homeport/writable")
		}
	}
	besideStep := "printf '%s\\n' '" + beside + "' > " + b + "/" + supervise.BesideFile
	if x.out != "" {
		// the project compiles its own renderer: it must have made it
		return join(append(steps, besideStep, superviseWrap(b))...)
	}
	// Inertia's SSR is optional: with no SSR bundle - where Inertia looks for
	// it, in its order - the app renders its pages in the browser, and
	// nothing runs beside the web
	return join("mkdir -p "+b+"/.homeport",
		// braced: a bare "s=;" would end the && chain the step sits in
		`{ s=; for f in bootstrap/ssr/ssr.js bootstrap/ssr/app.js bootstrap/ssr/ssr.mjs bootstrap/ssr/app.mjs; do if [ -f "$f" ]; then s=$f; break; fi; done; }`,
		"if [ -n \"$s\" ]; then "+join(append(run, besideStep)...)+"; else echo 'homeport: no Inertia SSR bundle (bootstrap/ssr/ssr.js, app.js, ssr.mjs or app.mjs): pages render in the browser'; fi",
		superviseWrap(b))
}

// reverbProcess adds Reverb's process to the plan, unless the app runs one of
// its own by that name.
func reverbProcess(p *Plan) error {
	if slices.ContainsFunc(p.Processes, func(x Process) bool { return x.Name == "reverb" }) {
		return nil
	}
	if len(p.Processes) >= MaxProcesses {
		// the build goes on without it, and says so
		p.Warnings = append(p.Warnings, fmt.Sprintf("Reverb isn't run: the app has %d processes already, the most it may have - drop one, "+
			"or run Reverb as one of them (named reverb, listening on $PORT)", len(p.Processes)))
		return nil
	}
	p.Processes = slices.SortedFunc(slices.Values(append(slices.Clone(p.Processes), Process{Name: "reverb", Run: ReverbRun})),
		func(a, b Process) int { return strings.Compare(a.Name, b.Name) })
	return nil
}

// laravelBootstrap is where a Laravel app configures itself, its health
// route among it.
const laravelBootstrap = "bootstrap/app.php"

// laravelHealthRe is withRouting's health: argument, a quoted path.
var laravelHealthRe = regexp.MustCompile(`\bhealth\s*:\s*['"](/[^'"]*)['"]`)

// laravelHealth is the path of the app's health route, as bootstrap/app.php
// names it (/up in every new app): it answers once the app boots, without
// what a page does (its database, its session). "" when it names none, or a
// path homeport wouldn't check (CheckHealthPath).
func (r reader) laravelHealth() string {
	b, err := r.read(laravelBootstrap)
	if err != nil {
		return ""
	}
	m := laravelHealthRe.FindSubmatch(b)
	if m == nil || CheckHealthPath(string(m[1])) != nil {
		return ""
	}
	return string(m[1])
}

// glibcBunSteps put the pinned glibc Bun at glibcBun, checked, and this
// build's arch as Bun names it in $t: what a compile for the sandbox runs on
// (the FrankenPHP image's Bun is musl's).
func glibcBunSteps() []string {
	return []string{
		"case $(uname -m) in x86_64) a=x64 t=x64 ;; aarch64) a=aarch64 t=arm64 ;; *) echo \"homeport: no Bun for $(uname -m)\" >&2; exit 1 ;; esac",
		"mkdir -p " + path.Dir(glibcBun),
		"curl -fsSL https://registry.npmjs.org/@oven/bun-linux-$a/-/bun-linux-$a-" + BunVersion + ".tgz | tar -xzO package/bin/bun > " + glibcBun,
		"chmod 755 " + glibcBun, checkSum(glibcBun, bunSum, "Bun"),
	}
}

// glibcCompile is a bun build --compile command run again for this build's
// arch on the glibc Bun (glibcBunSteps' $t), or the musl target it names,
// which the sandbox can't run.
func glibcCompile(cmd string) (again, musl string) {
	if t := targetRe.FindString(cmd); strings.Contains(t, "musl") {
		return "", strings.TrimLeft(t[len("--target"):], "= ")
	}
	return strings.Join(strings.Fields(targetRe.ReplaceAllString(cmd, "")), " ") +
		" --target=bun-linux-$t --compile-executable-path=" + glibcBun, ""
}

// superviseWrap writes the bundle b's .homeport/wrap: the web run through
// the supervisor, behind Laravel's config runner when the bundle has one
// (homeport's FrankenPHP base writes it, configcache.go).
func superviseWrap(b string) string {
	write := func(args string) string { return "printf '%s\\n' '" + args + "' > " + b + "/" + wrapFile }
	run := SuperviseFile + " supervise"
	return "if [ -f " + b + "/" + startPHPF + " ]; then " + write(run+" ./bin php-cli "+startPHPF) + "; else " + write(run) + "; fi"
}
