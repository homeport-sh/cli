// Package buildplan decides how a repository is built and what it produces -
// a binary that runs, a bundle (a folder run by its bin: a JavaScript app
// with its runtime, a PHP app with FrankenPHP), or a static site that's
// served - from the repository's
// own files. homeport.yaml is never needed: the toolchain's files (go.mod, a
// lockfile, a framework's config) say enough. Where it exists, its build
// fields are used; where a person said otherwise (Settings, from the UI),
// that wins.
//
// It reads files and runs nothing: they're untrusted. A builder runs it on a
// checkout; a control plane runs it on the few files it fetched (Files).
package buildplan

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// What a build produces.
const (
	Binary = "binary" // one executable, run by homeport
	Static = "static" // a folder of files, served as they are
	// a folder run by homeport: its executable is bin, at its top, run from
	// the folder; .homeport/writable lists the paths in it the app writes
	Bundle = "bundle"
)

// RSCKitMarker is what an rsc-kit build (0.29.6+) writes, in the app's
// folder: {"output":"server","compile":"<script>","binary":"<file>"} or
// {"output":"export","dir":"<folder>"}.
const RSCKitMarker = ".output/rsc-kit.json"

// ConfigFile is homeport's optional per-app config.
const ConfigFile = "homeport.yaml"

// Settings are what a person set about the build, each overriding what
// homeport.yaml or detection would say; empty is "detect it". The app's
// saved settings are one layer, one deploy's ("use once", With) another
// over them.
type Settings struct {
	Root    string `json:"root,omitempty"`    // the app's folder in the repository
	Kind    string `json:"kind,omitempty"`    // binary or static
	Install string `json:"install,omitempty"` // runs before the build command
	Command string `json:"command,omitempty"` // the build
	Output  string `json:"output,omitempty"`  // the binary, or the site's folder, relative to Root
	Run     string `json:"run,omitempty"`     // a binary's args (it's run as ./bin <run>)
	// Release: args to ./bin, run before a release goes live (migrations):
	// one command, or several run in order (Commands)
	Release Commands `json:"release,omitempty"`
	// NoRelease: the app has no release command - none is detected, and
	// homeport.yaml's is not run - where an empty Release is "detect it"
	NoRelease bool `json:"no_release,omitempty"`
	// StopGrace: how long the web gets to finish after SIGTERM before it's
	// killed, like 90s or 10m (CheckStopGrace); empty is homeport.yaml's,
	// else homeportd's default
	StopGrace string `json:"stop_grace,omitempty"`
	// Processes: the app's processes beside the web, replacing
	// homeport.yaml's when there are any
	Processes []Process `json:"processes,omitempty"`
	// Octane: a Laravel app served through Octane (true) or not (false);
	// nil is "whether it requires laravel/octane"
	Octane *bool `json:"octane,omitempty"`
	// Runtime: what runs a JavaScript app, bun or node; empty is what the
	// project says (its engines, version files, start script)
	Runtime string `json:"runtime,omitempty"`
	// Python: the Python line a Python app runs, like 3.13 (one of
	// PythonLines); empty is what the project says (its .python-version,
	// runtime.txt, requires-python)
	Python string `json:"python,omitempty"`
	// Packages: the system packages it ships with (packages.go), replacing
	// homeport.yaml's when there are any
	Packages []string `json:"packages,omitempty"`
	// Headers: the app's response headers, replacing homeport.yaml's when
	// there are any (headers.go)
	Headers []HeaderRule `json:"headers,omitempty"`
	// Assets: the folders of fingerprinted files kept for the next release
	// (CheckAssets), replacing homeport.yaml's and the detected ones when
	// there are any
	Assets []PlanAsset `json:"assets,omitempty"`
	// BackendPaths: a backend beside a renderer's paths (backend.go), in
	// place of homeport.yaml's and the ones rsc-kit's build names
	BackendPaths []string `json:"backend_paths,omitempty"`
	// API: false leaves an api/ folder alone (api.go); nil is "build its
	// handlers when it has some"
	API *bool `json:"api,omitempty"`
}

// IsZero says whether nothing is set.
func (s Settings) IsZero() bool {
	return s.Root == "" && s.Kind == "" && s.Install == "" && s.Command == "" && s.Output == "" &&
		s.Run == "" && len(s.Release) == 0 && !s.NoRelease && s.StopGrace == "" && len(s.Processes) == 0 && s.Octane == nil && s.Runtime == "" &&
		s.Python == "" && len(s.Packages) == 0 && len(s.Headers) == 0 && len(s.Assets) == 0 && len(s.BackendPaths) == 0 && s.API == nil
}

// With is s with what o sets in its place: one deploy's settings over the
// app's saved ones. What o leaves empty is s's; processes, packages,
// headers, assets and backend paths, when o has any, are o's alone.
func (s Settings) With(o Settings) Settings {
	pick := func(a, b string) string {
		if b != "" {
			return b
		}
		return a
	}
	out := Settings{Root: pick(s.Root, o.Root), Kind: pick(s.Kind, o.Kind), Install: pick(s.Install, o.Install),
		Command: pick(s.Command, o.Command), Output: pick(s.Output, o.Output), Run: pick(s.Run, o.Run),
		Release: slices.Clone(s.Release), NoRelease: s.NoRelease, StopGrace: pick(s.StopGrace, o.StopGrace),
		Processes: slices.Clone(s.Processes), Octane: s.Octane,
		Runtime: pick(s.Runtime, o.Runtime), Python: pick(s.Python, o.Python), Packages: slices.Clone(s.Packages), Headers: slices.Clone(s.Headers),
		Assets: slices.Clone(s.Assets), BackendPaths: slices.Clone(s.BackendPaths)}
	// a release command and none are one setting: o's, when it says either
	// (its commands, whole)
	if o.NoRelease {
		out.Release, out.NoRelease = nil, true
	} else if len(o.Release) > 0 {
		out.Release, out.NoRelease = slices.Clone(o.Release), false
	}
	if len(o.Processes) > 0 {
		out.Processes = slices.Clone(o.Processes)
	}
	if len(o.Packages) > 0 {
		out.Packages = slices.Clone(o.Packages)
	}
	if len(o.Headers) > 0 {
		out.Headers = slices.Clone(o.Headers)
	}
	if len(o.Assets) > 0 {
		out.Assets = slices.Clone(o.Assets)
	}
	if len(o.BackendPaths) > 0 {
		out.BackendPaths = slices.Clone(o.BackendPaths)
	}
	if o.Octane != nil {
		v := *o.Octane
		out.Octane = &v
	}
	out.API = s.API
	if o.API != nil {
		v := *o.API
		out.API = &v
	}
	return out
}

// Plan is how the app is built and what comes out.
type Plan struct {
	Kind      string `json:"kind"`                // Binary, Static or Bundle
	Framework string `json:"framework,omitempty"` // what was recognised, for people: SvelteKit, Astro, Go, ...
	Toolchain string `json:"toolchain"`           // go, bun, node, php, custom, or none (nothing to build)
	Image     string `json:"image,omitempty"`     // the toolchain's image; none for none
	Install   string `json:"install,omitempty"`
	Command   string `json:"command,omitempty"` // empty: nothing to build
	Build     string `json:"build,omitempty"`   // the app's own build: Command less homeport's bundling; empty when it has none
	Artifact  string `json:"artifact"`          // the binary, or the site's or bundle's folder, relative to Root
	Root      string `json:"root,omitempty"`    // the app's folder in the repository; "" is its root
	// SuggestedRoot: at a workspace's root whose build was said, the member
	// that's the app (workspace.go): the root directory to set, for
	// detection to read the app's folder; "" when there's none to suggest
	SuggestedRoot string `json:"suggested_root,omitempty"`
	// StaticFallback: Artifact is a guess at a binary; if the build makes
	// none, a site folder (build/, dist/ or out/ with an index.html) is
	// taken instead
	StaticFallback bool `json:"static_fallback,omitempty"`
	// RSCKit: an rsc-kit app, whose build says what it made. After Command
	// the builder reads RSCKitMarker: a server, compiled by one of the app's
	// scripts into a binary, or a static export. Kind and Artifact are then
	// only what a builder that doesn't read it falls back to.
	RSCKit bool `json:"rsc_kit,omitempty"`
	// Supervise: the web runs through homeport's supervisor (backend.go),
	// which the builder puts in the bundle as SuperviseFile - the CLI that
	// made the plan - for the bundle's .homeport/wrap to run. Backend: a
	// backend beside a renderer, whose paths the build leaves in the
	// bundle's .homeport/backend-paths, for the host.
	Supervise bool `json:"supervise,omitempty"`
	Backend   bool `json:"backend,omitempty"`

	// how a binary runs, from homeport.yaml or Settings (a PHP app's has a
	// default, PHPRun): checked by whoever
	// runs it (the CLI, the control plane), not here
	Run       string    `json:"run,omitempty"`
	Release   Commands  `json:"release,omitempty"`
	StopGrace string    `json:"stop_grace,omitempty"` // the web's (Settings.StopGrace)
	Processes []Process `json:"processes,omitempty"`
	// ReleaseReason: why the release command is the one detection chose
	// (release.go), or who said there's none; "" when a command was said,
	// or there's none to detect
	ReleaseReason string `json:"release_reason,omitempty"`
	// NoRelease: there's no release command because the build settings or
	// homeport.yaml said so (ReleaseReason says which). A Laravel app's
	// Release is then its views' caching alone.
	NoRelease bool `json:"no_release,omitempty"`
	// ReleaseDetected: the release command detection chose, as a person
	// would set it (a Laravel app's without the views' caching around it);
	// when one was said instead (a command, or none), it doesn't run
	ReleaseDetected string `json:"release_detected,omitempty"`
	// Octane: a PHP app served through Laravel Octane (PHPOctaneRun);
	// OctaneAvailable: it requires laravel/octane, so it could be
	Octane          bool `json:"octane,omitempty"`
	OctaneAvailable bool `json:"octane_available,omitempty"`

	// A JavaScript app's runtime - bun or node, the binary its bundle runs
	// as bin - its version, and why that one (for people: "its start
	// script runs bun src/index.ts"); the package manager that installs
	// it; and the path its health is checked on - homeport.yaml's health:
	// (CheckHealthPath), any app's, when it says one.
	Runtime        string `json:"runtime,omitempty"`
	RuntimeVersion string `json:"runtime_version,omitempty"`
	RuntimeReason  string `json:"runtime_reason,omitempty"`
	PackageManager string `json:"package_manager,omitempty"`
	Health         string `json:"health,omitempty"`
	// Compiled: the project's own build compiled its server with Bun, which
	// is what runs it (no runtime to choose)
	Compiled bool `json:"compiled,omitempty"`
	// Warnings: what detection chose that a person may want to know
	Warnings []string `json:"warnings,omitempty"`

	// SSR: "inertia" when a Laravel app's Inertia pages render on the
	// server - its SSR server runs beside the web, on Runtime (Node or
	// Bun) at RuntimeVersion, chosen as a JavaScript app's is (laravel.go).
	// Reverb: it runs Laravel Reverb, as the process reverb (ReverbRun),
	// which the app's WebSocket paths go to.
	SSR    string `json:"ssr,omitempty"`
	Reverb bool   `json:"reverb,omitempty"`

	// Env: the app's default environment, NAME=value - what its framework
	// reads that homeport would otherwise have the app set (Rocket's
	// ROCKET_PORT=$PORT); the bundle carries it (env.go), and the app's
	// own variables win. Nil when it has none, or no bundle to carry it.
	Env map[string]string `json:"env,omitempty"`

	// Packages: the system packages the builder unpacks into the release
	// (PackagesDir), by name
	Packages []PlanPackage `json:"packages,omitempty"`
	// Assets: the framework's fingerprinted files, by folder and URL path
	// (assets.go): the builder keeps them beside the server, for the
	// release after it to answer a tab opened before that deploy
	Assets []PlanAsset `json:"assets,omitempty"`
	// Public: the build writes homeport's public tree (.homeport/public,
	// docs/edge-caching.md) in the app's folder, for the builder to ship
	// with the release - a binary has no folder of its own for it
	// (homeportd's PlanPublic)
	Public bool `json:"public,omitempty"`
	// Headers: the app's response headers - homeport.yaml's, or the
	// settings' when they have any (headers.go); a static site's too
	Headers []HeaderRule `json:"headers,omitempty"`
	// Queue: the app's background jobs, detected or homeport.yaml's
	// (queue.go); nil when it has none
	Queue *Queue `json:"queue,omitempty"`
	// Crons: the jobs homeport.yaml declares (crons.go), by name; nil none
	Crons []Cron `json:"crons,omitempty"`
	// API: the api/ folder's handlers, built into the app's server
	// (api.go); nil when it has none, or is left alone
	API *PlanAPI `json:"api,omitempty"`

	// a bundle's build, and what makes the bundle from what it left
	// (Command is both): a build command someone sets replaces the first;
	// setup is what the image needs before any install (Bun in a Node
	// image, corepack's pnpm), which an install someone sets keeps
	build, assemble, setup string
	// laravelViews: the bundle has the release runner that compiles
	// Laravel's views (laravel.go)
	laravelViews bool
	// phpRoot: a PHP app's document root, in its folder - public, or . for
	// an app whose files are at its top (php.go)
	phpRoot string
	// rscKitApp: an rsc-kit app, whatever builds it (RSCKit is whether
	// homeport's build does): its binary runs src/commands/<name> as
	// ./app <name>, which its queue and release command are
	rscKitApp bool
}

// Process is one of the app's processes beside the web. StopGrace is how
// long it gets to finish after SIGTERM before it's killed (CheckStopGrace),
// empty homeportd's default. It has no size of its own: homeport runs each
// at the app's memory, which follows the app.
type Process struct {
	Name      string `json:"name"`
	Run       string `json:"run"`
	StopGrace string `json:"stop_grace,omitempty"`
}

// phpReleases are the PHP lines homeport runs, oldest first: each one in
// security support (php.net/supported-versions), at its latest release, on
// its own FrankenPHP base (images/frankenphp in homeport's repository): a
// static FrankenPHP 1.14.1 with that PHP and the standard extensions, built
// once, that bundles ship (frankenphp-bundle); composer, and Bun 1.4.5 for
// front-end assets. A Laravel bundle's php.ini has opcache skip timestamp
// checks and keep what it compiles, in the release's storage/, across
// wakes. An app runs on the newest line its composer.json and composer.lock
// allow (php.go). Pinned by digest: a tag can be pushed again.
var phpReleases = []phpRelease{
	{"8.3.38", "sha256:c16a9f650e2fd944e9fbde91056c3c73ec86a4b18f370a06f8a0a573593a8c8a"},
	{"8.4.29", "sha256:ae7b91b672d3d0a68394baa2f911b05003551d3dab889201bc4900c659292b74"},
	{"8.5.14", "sha256:b0066fdb78783a73dd707697e4f0c0a60bb99a2f7e66e90908d54e9e2ec45cd2"},
}

type phpRelease struct{ Version, Digest string }

// frankenPHPTag is the rest of a FrankenPHP base's tag, after its PHP line:
// FrankenPHP's version and Bun's
const frankenPHPTag = "1.14.1-bun1.4.5-2"

// PHPVersions are the PHP lines homeport runs (8.5), oldest first.
var PHPVersions = func() (v []string) {
	for _, r := range phpReleases {
		v = append(v, phpLine(r.Version))
	}
	return v
}()

// FrankenPHPImage is the newest PHP line's FrankenPHP base: a PHP app's
// unless what it requires rules that line out.
var FrankenPHPImage = phpImage(PHPVersions[len(PHPVersions)-1])

func phpLine(v string) string {
	major, rest, _ := strings.Cut(v, ".")
	minor, _, _ := strings.Cut(rest, ".")
	return major + "." + minor
}

// phpImage is a PHP line's FrankenPHP base; "" for a line homeport doesn't run.
func phpImage(line string) string {
	for _, r := range phpReleases {
		if phpLine(r.Version) == line {
			return "ghcr.io/homeport-sh/frankenphp:" + line + "-" + frankenPHPTag + "@" + r.Digest
		}
	}
	return ""
}

// BundleDir is where a PHP app's build puts its bundle, in the app's folder.
const BundleDir = ".homeport-bundle"

// PHPRun is how a PHP app's bundle runs when nothing says: FrankenPHP (its
// bin) with the config frankenphp-bundle writes for it, which serves
// public/ on the port homeport gives it ($PORT, from the environment) and
// tells the app its visitor as homeport's proxy says - the visitor's
// address and https, whatever proxies the app trusts, with nothing of the
// app's changed (no TrustProxies, no config/trustedproxy.php); with no args
// it would print its help and exit. PHPOctaneRun serves an app that uses Octane in FrankenPHP's
// worker mode, through Octane's worker: the config frankenphp-bundle writes
// for it (octane:frankenphp's, without artisan in front; HOMEPORT_WORKERS
// workers, 2 by default, which the smallest size has the memory for).
const (
	PHPRun       = "run --config .homeport/web.caddyfile --adapter caddyfile"
	PHPOctaneRun = "run --config .homeport/octane.caddyfile --adapter caddyfile"
)

// LaravelCaches is what a Laravel app's build caches before it's bundled:
// its events, which depend on neither its environment nor its path, so that
// a wake doesn't make them (each is files read, and in a sandbox that's
// slow). Not its config, which holds the environment: the app gets that when
// it runs, and it changes without a build. Not its routes or its compiled
// views: a cached route closure keeps its file's absolute path (Laravel's own
// /up loads its page by it), and Blade names each compiled view by its
// template's (unless the app sets view.relative_hash); the build's path isn't
// the release's, so the release command caches both, where the app serves
// from (laravel.go). An app whose artisan needs its environment to boot is
// built without the cache, and says so. Braced, so its fallback catches only
// artisan's failure: the builder runs install && command, and a failed
// install must stop the build.
const LaravelCaches = "{ php artisan event:cache" +
	" || echo \"homeport: built without Laravel's event cache (artisan couldn't make it here); the app runs without it\" >&2; }"

// SiteFolders are where a build's static site lands, tried in order when a
// guessed binary isn't there.
var SiteFolders = []string{"build", "dist", "out"}

// Files are the files Detect reads, relative to the app's folder: a control
// plane fetches just these to show what a build will do, and an api/
// folder's (APIFiles). Not a Laravel
// app's app/ and database/migrations, which its queue's detection scans
// (queue.go): the builder's plan says what that found.
func Files() []string {
	return slices.Concat([]string{ConfigFile, "go.mod", "composer.json", "composer.lock", "index.php", "public/index.php", laravelBootstrap, "package.json", "bun.lock", "bun.lockb",
		"package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock", ".nvmrc", ".node-version", ".bun-version", "index.html",
		"astro.config.mjs", "astro.config.ts", "astro.config.js", "astro.config.mts"}, svelteConfigs, nextConfigs, nuxtConfigs, nitroConfigs, releaseFiles(), pythonFiles(), rustFiles(), queueFiles(), apiForeign)
}

var (
	versionRe = regexp.MustCompile(`^[0-9]{1,3}(\.[0-9]{1,4}){0,2}$`)
	imageRe   = regexp.MustCompile(`^[a-z0-9]+([._/-][a-z0-9]+)*(:[A-Za-z0-9._-]{1,128})?(@sha256:[0-9a-f]{64})?$`)
	// a folder or file inside the repository: plain names, no .., no spaces
	relRe        = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$`)
	astroServer  = regexp.MustCompile(`output\s*:\s*['"](server|hybrid)['"]|adapter\s*:`)
	maxCommandSz = 1000
)

// fileConfig is what Detect reads of homeport.yaml.
type fileConfig struct {
	Build struct {
		Command  string `yaml:"command"`
		Artifact string `yaml:"artifact"`
		Image    string `yaml:"image"`
	} `yaml:"build"`
	Static    string                   `yaml:"static"`
	Runtime   string                   `yaml:"runtime"`
	Run       string                   `yaml:"run"`
	Release   *Commands                `yaml:"release"` // a command or a list; "", [] or none says there's none: not detected
	StopGrace string                   `yaml:"stop_grace"`
	Health    string                   `yaml:"health"` // the path its health is checked on (CheckHealthPath)
	Processes map[string]processConfig `yaml:"processes"`
	Packages  []string                 `yaml:"packages"`
	Headers   []HeaderRule             `yaml:"headers"`
	Queue     *queueConfig             `yaml:"queue"`
	Crons     map[string]cronConfig    `yaml:"crons"`
	Assets    []PlanAsset              `yaml:"assets"`  // in place of the detected ones (CheckAssets)
	Backend   *backendConfig           `yaml:"backend"` // a backend beside a renderer's paths (backend.go)
	API       *bool                    `yaml:"api"`     // false: api/ is left alone
}

type processConfig struct {
	Run       string `yaml:"run"`
	StopGrace string `yaml:"stop_grace"`
	// sized: the memory or cpu it said, which homeport refuses (Detect)
	sized string
}

// UnmarshalYAML: a process is its args ("worker: queue:work") or run and
// stop grace. A memory or cpu is noted, to be refused with its name.
func (p *processConfig) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		return n.Decode(&p.Run)
	}
	for i := 0; i+1 < len(n.Content) && n.Kind == yaml.MappingNode; i += 2 {
		if k := n.Content[i].Value; (k == "memory" || k == "cpu") && p.sized == "" {
			p.sized = k
		}
	}
	type plain processConfig
	return n.Decode((*plain)(p))
}

// Check says whether settings are well-formed, before anything reads them.
func (s Settings) Check() error {
	for name, v := range map[string]string{"root directory": s.Root, "kind": s.Kind, "runtime": s.Runtime, "install command": s.Install,
		"build command": s.Command, "output": s.Output, "start command": s.Run, "stop grace": s.StopGrace} {
		if err := checkText(name, v); err != nil {
			return err
		}
	}
	for _, p := range s.Processes {
		for name, v := range map[string]string{"process name": p.Name, "process command": p.Run, "process stop grace": p.StopGrace} {
			if err := checkText(name, v); err != nil {
				return err
			}
		}
	}
	if s.Root != "" && (!relPath(s.Root) || s.Root == ".") {
		return fmt.Errorf("root directory %q must be a folder inside the repository", s.Root)
	}
	if s.Output != "" && !relPath(s.Output) {
		return fmt.Errorf("output %q must be a path inside the app's folder", s.Output)
	}
	if s.NoRelease && len(s.Release) > 0 {
		return fmt.Errorf("release command %q, and none: one or the other", s.Release.String())
	}
	if s.Kind != "" && s.Kind != Binary && s.Kind != Static {
		return fmt.Errorf("kind %q: binary or static", s.Kind)
	}
	if s.Runtime != "" && s.Runtime != "bun" && s.Runtime != "node" {
		return fmt.Errorf("runtime %q: bun or node", s.Runtime)
	}
	if s.Python != "" && !slices.Contains(PythonLines(), s.Python) {
		return fmt.Errorf("python %q: one of %s", s.Python, strings.Join(PythonLines(), ", "))
	}
	if err := CheckHeaders(s.Headers); err != nil {
		return err
	}
	for name, v := range map[string]string{"install": s.Install, "build": s.Command, "run": s.Run} {
		if len(v) > maxCommandSz || strings.ContainsAny(v, "\n\r\x00") {
			return fmt.Errorf("%s command: one line, at most %d characters", name, maxCommandSz)
		}
	}
	// how it runs: by the sandbox's rules
	if err := CheckRun(s.Run); err != nil {
		return err
	}
	if err := CheckReleases(s.Release); err != nil {
		return err
	}
	if err := CheckStopGrace("the web", s.StopGrace); err != nil {
		return err
	}
	if err := CheckPackages(s.Packages); err != nil {
		return err
	}
	if _, err := CheckAssets(s.Assets); err != nil {
		return err
	}
	if err := CheckBackendPaths(s.BackendPaths); err != nil {
		return err
	}
	if err := checkHostCall(s.BackendPaths); err != nil {
		return err
	}
	return CheckProcesses(s.Processes)
}

func relPath(p string) bool {
	p = strings.TrimPrefix(p, "./")
	if p == "." {
		return true
	}
	if !relRe.MatchString(p) {
		return false
	}
	return !slices.Contains(strings.Split(p, "/"), "..")
}

func clean(p string) string {
	p = path.Clean(strings.TrimPrefix(p, "./"))
	return p
}

// Detect says how the app in fsys (a repository) builds.
func Detect(fsys fs.FS, s Settings) (Plan, error) {
	if err := s.Check(); err != nil {
		return Plan{}, err
	}
	r := reader{fsys: fsys, root: "."}
	if s.Root != "" {
		r.root = clean(s.Root)
		if st, err := lstat(fsys, r.root); err != nil || !st.IsDir() {
			return Plan{}, fmt.Errorf("root directory %q isn't a folder in the repository", s.Root)
		}
	}
	// a workspace's root, with nothing said about how it builds: its app
	var member *rootApp
	if s.Root == "" && s.Command == "" && s.Output == "" && s.Kind == "" && !r.exists(ConfigFile) {
		a, err := r.workspaceApp()
		if err != nil {
			return Plan{}, err
		}
		if a != nil {
			member, r.root, r.script = a, a.dir, a.script
		}
	}
	// a workspace's root, with how it builds said: planned as said, but the
	// app is a member, whose folder detection doesn't read
	suggest := ""
	if member == nil && r.root == "." {
		suggest = r.saidMember(s.Output)
	}
	r.wsRoot = member != nil || suggest != ""
	var cfg fileConfig
	if b, err := r.read(ConfigFile); err == nil {
		if err := yaml.Unmarshal(b, &cfg); err != nil {
			return Plan{}, fmt.Errorf("%s: %w", ConfigFile, err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return Plan{}, err
	}

	if cfg.Runtime != "" && cfg.Runtime != "bun" && cfg.Runtime != "node" {
		return Plan{}, fmt.Errorf("%s: runtime %q: bun or node", ConfigFile, cfg.Runtime)
	}
	if err := CheckPackages(cfg.Packages); err != nil {
		return Plan{}, fmt.Errorf("%s: %w", ConfigFile, err)
	}
	if err := CheckHeaders(cfg.Headers); err != nil {
		return Plan{}, fmt.Errorf("%s: %w", ConfigFile, err)
	}
	fileCrons, err := crons(cfg.Crons)
	if err != nil {
		return Plan{}, fmt.Errorf("%s: %w", ConfigFile, err)
	}
	fileAssets, err := CheckAssets(cfg.Assets)
	if err != nil {
		return Plan{}, fmt.Errorf("%s: %w", ConfigFile, err)
	}
	if err := checkFileHealth(cfg.Health); err != nil {
		return Plan{}, err
	}
	if err := checkUnsized(cfg.Processes); err != nil {
		return Plan{}, err
	}
	p, err := r.detect(cfg, s)
	if err != nil {
		return Plan{}, err
	}
	if !p.Backend && (cfg.Backend != nil || len(s.BackendPaths) > 0) {
		return Plan{}, errors.New("backend paths are a backend's beside an rsc-kit renderer, and this app has none: package.json with @rsc-kit/core, " +
			"built with Bun (bun.lock), beside a PHP, Go, Rust or Python app, with no build command or output said")
	}
	if s.Root != "" || member != nil {
		p.Root = r.root
	}
	if p.Toolchain == "node" || p.Toolchain == "bun" || p.Toolchain == "none" || p.Backend {
		p.Warnings = append(p.Warnings, r.apiWarnings(&p, cfg, s)...)
	}
	if fw := r.strayPython(); fw != "" && p.Toolchain != "python" {
		f := "requirements.txt"
		if !r.exists(f) {
			f = "pyproject.toml"
		}
		p.Warnings = append(p.Warnings, fmt.Sprintf("%s names %s, but no %s app is at the top level (%s): this builds the JavaScript app - "+
			"to deploy the Python service, make another app with its folder as the root directory", f, fw, fw, strings.Join(pyEntries[:4], ", ")))
	}
	if strings.HasPrefix(p.Image, "node:") && r.exists("package.json") {
		if w := r.oldNodeWarning(r.pkg()); w != "" {
			p.Warnings = append(p.Warnings, w)
		}
	}
	if member != nil {
		p.Warnings = append(p.Warnings, member.why+": set the root directory to build another")
	}
	if suggest != "" {
		p.SuggestedRoot = suggest
		p.Warnings = append(p.Warnings, "the repository's root is a workspace, and its app is "+suggest+": set the root directory to "+suggest+
			", with the build command and output relative to it, for detection to read the app's folder (its queue, its release command)")
	}
	if cfg.Run != "" {
		p.Run = cfg.Run
	}
	// homeport.yaml's release: "", [] or none says there's none
	fileNone := cfg.Release != nil && (len(*cfg.Release) == 0 || len(*cfg.Release) == 1 && slices.Contains([]string{"", "none"}, strings.TrimSpace((*cfg.Release)[0])))
	if cfg.Release != nil && !fileNone {
		p.Release = *cfg.Release
	}
	for _, name := range slices.Sorted(maps.Keys(cfg.Processes)) {
		pc := cfg.Processes[name]
		p.Processes = append(p.Processes, Process{Name: name, Run: pc.Run, StopGrace: pc.StopGrace})
	}
	p.StopGrace = cfg.StopGrace

	// the person's say, last
	if p.assemble != "" && (s.Kind != "" && s.Kind != p.Kind || s.Output != "") {
		// they said it's a binary or a site: the build is just the build,
		// and what it makes is theirs to say how to run
		p.Command, p.assemble, p.Kind, p.Runtime, p.RuntimeVersion, p.RuntimeReason, p.Health = p.build, "", Binary, "", "", "", ""
		p.Artifact, p.Run = "server", cfg.Run
	}
	if s.Kind != "" && s.Kind != p.Kind {
		p.Kind, p.StaticFallback = s.Kind, false
		if s.Output == "" {
			p.Artifact = map[string]string{Binary: "server", Static: "dist"}[s.Kind]
		}
	}
	if s.Install != "" {
		p.Install = join(p.setup, s.Install)
	}
	if s.Kind != "" || s.Command != "" || s.Output != "" {
		p.RSCKit, p.Public = false, false // the person said what the build makes
	}
	if s.Command != "" {
		p.Command = join(s.Command, p.assemble) // a bundle is still made from what it leaves
		if p.Toolchain == "none" {
			return Plan{}, errors.New("a build command needs a toolchain: there's no package.json, go.mod, Cargo.toml, composer.json or index.php in the app's folder")
		}
	}
	if s.Output != "" {
		p.Artifact, p.StaticFallback = clean(s.Output), false
	}
	if p.Command == "" && p.Install != "" {
		// an install with nothing after it: the builder runs install && build
		return Plan{}, errors.New("nothing builds this app: package.json has no build script - set a build command")
	}
	if s.Run != "" {
		p.Run = s.Run
	}
	if len(s.Release) > 0 {
		p.Release = slices.Clone(s.Release)
	}
	switch {
	case s.NoRelease:
		p.Release, p.NoRelease, p.ReleaseReason = nil, true, "none: set by the build settings"
	case len(s.Release) == 0 && fileNone:
		said := "[]"
		if len(*cfg.Release) == 1 {
			said = strconv.Quote((*cfg.Release)[0])
		}
		p.NoRelease, p.ReleaseReason = true, "none: set by homeport.yaml (release: "+said+")"
	}
	if len(p.Release) == 0 && !p.NoRelease {
		var warning, detected string
		detected, p.ReleaseReason, warning = r.detectRelease(&p)
		p.Release, p.ReleaseDetected = One(detected), detected
		if warning != "" {
			p.Warnings = append(p.Warnings, warning)
		}
	} else {
		// said instead: what detection would have run, for a person to see
		// what they turned off; it isn't run, so its warnings don't apply
		p.ReleaseDetected, _, _ = r.detectRelease(&p)
	}
	if s.StopGrace != "" {
		p.StopGrace = s.StopGrace
	}
	if cfg.Assets != nil {
		if p.Kind == Static {
			return Plan{}, fmt.Errorf("%s: assets: a static site's files are served as they are, with no server to keep old ones beside", ConfigFile)
		}
		p.Assets = fileAssets
	}
	if len(s.Assets) > 0 {
		if p.Kind == Static {
			return Plan{}, errors.New("assets: a static site's files are served as they are, with no server to keep old ones beside")
		}
		p.Assets, _ = CheckAssets(s.Assets) // the person's, in place of the file's (checked with the settings)
	}
	p.Headers = cfg.Headers
	if p.Crons = fileCrons; p.Crons != nil && p.Kind == Static {
		return Plan{}, fmt.Errorf("%s: %w", ConfigFile, errStaticCrons)
	}
	if len(s.Headers) > 0 {
		p.Headers = slices.Clone(s.Headers) // the person's, in place of the file's
	}
	if len(s.Processes) > 0 {
		p.Processes = slices.SortedFunc(slices.Values(s.Processes), func(a, b Process) int { return strings.Compare(a.Name, b.Name) })
	}
	if s.Python != "" && p.Toolchain != "python" {
		return Plan{}, errors.New("a Python version is for Python apps: this one isn't built as a Python app")
	}
	php := p.Toolchain == "php" && p.Kind == Bundle
	if s.Octane != nil && *s.Octane && !php {
		return Plan{}, errors.New("Octane is for Laravel apps: this one isn't built as a PHP app")
	}
	if php && s.Command != "" {
		// the person's build makes the bundle: nothing of SSR's is in it
		p.SSR, p.Runtime, p.RuntimeVersion, p.RuntimeReason, p.Supervise = "", "", "", "", false
	}
	if php && p.laravelViews && s.Command == "" {
		cacheViewsOnRelease(&p)
	}
	if php && r.requires("laravel/reverb") {
		p.Reverb = true
		if err := reverbProcess(&p); err != nil {
			return Plan{}, err
		}
	}
	if php && p.laravelViews && s.Command == "" {
		cacheConfigOnStart(&p) // its config cached as each starts (configcache.go)
	}
	if php {
		p.OctaneAvailable = r.requires("laravel/octane")
		// a start command a person set wins; else their Octane switch, over
		// homeport.yaml's run; else the file's, else whether it requires Octane
		octane := p.Run == "" && p.OctaneAvailable
		if s.Run == "" && s.Octane != nil {
			octane = *s.Octane
			if octane || p.Run == PHPOctaneRun {
				p.Run = ""
			}
		}
		if octane && !p.OctaneAvailable {
			return Plan{}, errors.New("Octane is on, but composer.json doesn't require laravel/octane: composer require laravel/octane, or turn Octane off")
		}
		switch {
		case octane:
			p.Run, p.Octane = PHPOctaneRun, true
		case p.Run == "":
			p.Run = PHPRun
		default:
			p.Run, p.Octane = phpServerRoot(p.Run, p.phpRoot), p.Run == PHPOctaneRun
		}
	}
	switch {
	case php && r.requires("laravel/framework"):
		p.Queue = r.laravelQueue(p.laravelViews && s.Command == "")
	case p.rscKitApp || (p.Kind == Bundle && (p.Toolchain == "node" || p.Toolchain == "bun")):
		p.Queue = r.jsQueue(&p)
	}
	if cfg.Queue != nil {
		if p.Queue, err = cfg.Queue.over(p.Queue); err != nil {
			return Plan{}, fmt.Errorf("%s: %w", ConfigFile, err)
		}
	}
	packages := cfg.Packages
	if len(s.Packages) > 0 {
		packages = s.Packages
	}
	if p.Kind == Static && len(packages) > 0 {
		return Plan{}, errStaticPackages
	}
	p.Packages = planPackages(packages)
	if p.Toolchain == "python" && p.Kind == Bundle && p.assemble != "" {
		r.pyAsTyped(&p) // commands as a person types them (python.go)
	}
	switch {
	case s.Command != "":
		p.Build = s.Command
	case p.assemble != "":
		p.Build = p.build
	case php && cfg.Build.Command == "":
		// frankenphp-bundle, and Laravel's caches: homeport's
	default:
		p.Build = p.Command
	}
	if err := shipEnv(&p); err != nil {
		return Plan{}, err
	}
	if php && !p.Backend && r.requires("laravel/framework") {
		p.Health = r.laravelHealth() // beside rsc-kit, the renderer answers it: left
	}
	if cfg.Health != "" {
		p.Health = cfg.Health // whatever runs, the file's: a site's cleared below
	}
	if p.Kind == Static {
		p.Run, p.Release, p.ReleaseReason, p.StopGrace, p.Processes = "", nil, "", "", nil // nothing runs
		p.NoRelease, p.ReleaseDetected = false, ""
		p.Runtime, p.RuntimeVersion, p.RuntimeReason, p.Health = "", "", "", ""
		p.SSR, p.Reverb, p.Queue, p.Supervise, p.Backend = "", false, nil, false, false
	}
	return p, nil
}

// detect is the plan from the repository's files, homeport.yaml and the
// runtime a person set.
func (r reader) detect(cfg fileConfig, s Settings) (Plan, error) {
	p := Plan{Kind: Binary, Command: cfg.Build.Command, Artifact: cfg.Build.Artifact}
	if p.Artifact == "" {
		p.Artifact, p.StaticFallback = "server", true
	}
	if !relPath(p.Artifact) {
		return Plan{}, fmt.Errorf("build.artifact %q must be a path inside the repository", p.Artifact)
	}
	p.Artifact = clean(p.Artifact)
	if cfg.Static != "" {
		if !relPath(cfg.Static) {
			return Plan{}, fmt.Errorf("static %q must be a folder inside the repository", cfg.Static)
		}
		p.Kind, p.Artifact, p.StaticFallback = Static, clean(cfg.Static), false
	}

	// nothing in the folder says how it builds, and a Go module is above it
	goAbove := cfg.Build.Image == "" && !r.exists("go.mod") && !r.phpApp() && !r.python() &&
		!r.exists("package.json") && !r.exists("index.html") && !r.exists("Cargo.toml") && r.goModuleAbove()

	// a workspace member: its lockfile is its workspace's, above it
	if cfg.Build.Image == "" && !r.phpApp() && !r.exists("go.mod") && r.exists("package.json") && !r.hasLockfile() && !r.python() && !r.rustApp() {
		w, err := r.findWorkspace()
		if err != nil {
			return Plan{}, err
		}
		r.ws = w
	}
	// a backend with an rsc-kit renderer beside it (backend.go)
	pair := r.pairs(cfg, s)

	switch {
	case cfg.Build.Image != "":
		if !imageRe.MatchString(cfg.Build.Image) || len(cfg.Build.Image) > 255 {
			return Plan{}, fmt.Errorf("build.image %q isn't an image reference", cfg.Build.Image)
		}
		if p.Command == "" {
			return Plan{}, errors.New("build.image needs a build.command: what to run in it")
		}
		p.Toolchain, p.Image, p.Framework = "custom", cfg.Build.Image, "Custom image"
	case r.phpApp():
		// PHP: a bundle with homeport's FrankenPHP as bin (php.go)
		if err := r.php(&p, cfg, s, pair); err != nil {
			return Plan{}, err
		}
	case r.exists("go.mod") || goAbove:
		v, err := r.goVersion()
		if err != nil {
			return Plan{}, err
		}
		p.Toolchain, p.Image, p.Framework = "go", "golang:"+v, "Go"
		if p.Command == "" {
			p.Command = `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ` + p.Artifact + " ."
		}
	case r.rustApp():
		// Rust: cargo builds its binary, bundled with the app's files (rust.go)
		if err := r.rs(&p, cfg); err != nil {
			return Plan{}, err
		}
	case r.python():
		// Python: its interpreter in the bundle, as bin (python.go)
		if err := r.py(&p, cfg, cmpOr(s.Run, cfg.Run), s.Python); err != nil {
			return Plan{}, err
		}
	case r.exists("package.json") && (r.hasLockfile() || r.ws != nil):
		runtime, from := saidRuntime(cfg, s)
		if err := r.js(&p, cfg, s, runtime, from); err != nil {
			return Plan{}, err
		}
	case r.exists("package.json") && !r.exists("index.html"):
		// handlers, with nothing to install: nothing to lock (api.go)
		if len(r.deps()) == 0 {
			if ok, err := r.apiOnly(&p, cfg, s); ok || err != nil {
				return p, err
			}
		}
		return Plan{}, errors.New("package.json without a lockfile: commit the lockfile (package-lock.json, pnpm-lock.yaml, yarn.lock or bun.lock), so the build installs what you tested")
	case r.exists("index.html"):
		// plain HTML: nothing to build, the folder is the site - and the
		// server of its api/ folder's handlers, when there are some
		p.Toolchain, p.Framework, p.Kind, p.Artifact, p.StaticFallback = "none", "HTML", Static, ".", false
		if cfg.Static != "" {
			p.Artifact = clean(cfg.Static)
		}
		if !r.exists("package.json") || len(r.deps()) == 0 {
			a, err := r.apiAt(cfg, s, ".")
			if err != nil {
				return Plan{}, err
			}
			if a != nil {
				rt, from := saidRuntime(cfg, s)
				return p, r.apiApp(&p, a, cfg, ".", "", rt, from)
			}
		}
	case r.exists("Cargo.toml") && !r.exists("package.json"):
		return Plan{}, errors.New(r.rustNotAnApp())
	default:
		// api/ alone: the app is its handlers (api.go)
		if ok, err := r.apiOnly(&p, cfg, s); ok || err != nil {
			return p, err
		}
		return Plan{}, errors.New(r.unknown())
	}
	if pair && p.Kind != Static {
		var given []string
		if cfg.Backend != nil {
			given = cfg.Backend.Paths
		}
		if len(s.BackendPaths) > 0 {
			given = s.BackendPaths
		}
		if err := r.pair(&p, given); err != nil {
			return Plan{}, err
		}
	}
	return p, nil
}

// rscKit: an rsc-kit app's build decides between a server and a static
// export (RSCKit), unless homeport.yaml said what it makes. Its default
// binary, else a site in dist/, is what an older builder falls back to.
func (r reader) rscKit(p *Plan, cfg fileConfig) {
	p.Framework, p.rscKitApp = "rsc-kit", true
	// what its server embeds, as its build left it
	p.Assets = []PlanAsset{{From: ".output/public/assets", At: "/assets"}}
	if cfg.Static != "" || cfg.Build.Command != "" || cfg.Build.Artifact != "" {
		return
	}
	p.RSCKit, p.Artifact, p.StaticFallback = true, "dist/app", true
	// its server is a binary: the files its manifest lists (rsc-kit
	// 0.35.0+), for the builder to ship as the release's public tree
	p.Command, p.Public = join(p.Command, filesStep()), true
}

// PlanAsset is a folder of fingerprinted files the build makes, in the
// app's folder (From), and the URL path they're served at (At).
type PlanAsset struct {
	From string `json:"from" yaml:"from"`
	At   string `json:"at" yaml:"at"`
}

// servers are packages that mean the app runs a server, not a site.
var servers = []string{"@rsc-kit/core", "next", "nuxt", "@remix-run/node", "@react-router/node", "@tanstack/react-start", "@tanstack/solid-start",
	"hono", "express", "elysia", "fastify", "koa", "@nestjs/core", "@sveltejs/adapter-node", "@sveltejs/adapter-bun", "@astrojs/node"}

var staticPagesRe = regexp.MustCompile("\\bpages\\s*:\\s*['\"`]([^'\"`]+)['\"`]")

// site recognises a JavaScript project whose build is a static site, from its
// packages and config: where the site lands, unless something said otherwise.
func (r reader) site(p *Plan, cfg fileConfig) bool {
	deps := r.deps()
	// a SvelteKit config importing adapter-static is a site, whatever
	// server adapter is installed beside it
	imported := r.svelteAdapters()
	static := deps["@sveltejs/adapter-static"] && len(imported) == 1 && imported[0] == "@sveltejs/adapter-static"
	if !static && slices.ContainsFunc(servers, func(s string) bool { return deps[s] }) {
		return false
	}
	framework, folder := "", ""
	switch {
	case deps["@sveltejs/adapter-static"]:
		// its pages: where it writes the site (build)
		framework, folder = "SvelteKit", "build"
		if m := staticPagesRe.FindSubmatch(r.svelteAdapterCallOf("@sveltejs/adapter-static")); m != nil && relPath(string(m[1])) {
			folder = clean(string(m[1]))
		}
	case deps["astro"]:
		if r.astroServerOutput() {
			return false
		}
		framework, folder = "Astro", "dist"
	case deps["vite"] && !deps["@sveltejs/kit"]:
		framework, folder = "Vite", "dist"
	default:
		return false
	}
	p.Framework = framework
	if cfg.Static == "" && cfg.Build.Artifact == "" {
		p.Kind, p.Artifact, p.StaticFallback = Static, folder, false
	}
	return true
}

// reader reads the app's files: regular files only, never through a symlink
// (which could point anywhere on a builder), at most 1 MiB each.
type reader struct {
	fsys fs.FS
	root string
	ws   *workspace // the app's workspace, when it's a member (workspace.go)
	// gomod is the folder of the Go module the app's folder is in, when
	// its go.mod is above it: "" when it's the app's own
	gomod string
	// script is the app's build script, when its workspace's root runs
	// another (workspace.go): "" is build
	script string
	// wsRoot: the app is a workspace's root, or a member it picked, with
	// no root directory set: its api/ folder is left alone (api.go)
	wsRoot bool
}

// buildScript is the package.json script that builds the app.
// projectFiles: what tells an app apart, any one of them in its folder
var projectFiles = []string{"package.json", "go.mod", "composer.json", "index.php", "public/index.php", "Cargo.toml", "pyproject.toml", "requirements.txt", "index.html"}

// unknown is why a folder with no project in it can't be built: the
// folders just below it that hold one, to set as the app's folder, when
// there are any (the app is in web/ of its repository), else what was
// looked for.
func (r reader) unknown() string {
	var below []string
	for _, f := range FoldersBelow(r.fsys, r.root) {
		below = append(below, strconv.Quote(f))
	}
	if len(below) > 0 {
		return "can't tell how to build this app: its folder has no project, but " + strings.Join(below, ", ") +
			" does - set it as the app's folder in the build settings"
	}
	return "can't tell how to build this app: no package.json, go.mod, composer.json, index.php, Cargo.toml, pyproject.toml, requirements.txt or index.html in its folder - " +
		"set the app's folder, or the build and output, in the app's build settings"
}

// FoldersBelow is the folders just below root in fsys that hold a project,
// when root holds none (the app is in web/ of its repository): the folder
// to build instead. Nil when root holds one, or nothing below does.
func FoldersBelow(fsys fs.FS, root string) []string {
	if slices.ContainsFunc(projectFiles, reader{fsys: fsys, root: root}.exists) {
		return nil
	}
	var below []string
	entries, _ := fs.ReadDir(fsys, cmpOr(root, "."))
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || e.Name() == "node_modules" {
			continue
		}
		sub := reader{fsys: fsys, root: path.Join(root, e.Name())}
		if slices.ContainsFunc(projectFiles, sub.exists) {
			below = append(below, path.Join(root, e.Name()))
		}
	}
	return below
}

func (r reader) buildScript() string { return cmpOr(r.script, "build") }

func (r reader) name(n string) string { return path.Join(r.root, n) }

func (r reader) read(n string) ([]byte, error) {
	p := r.name(n)
	st, err := lstat(r.fsys, p)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", n)
	}
	f, err := r.fsys.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 1<<20))
}

// lstat is Lstat where the filesystem can tell links apart (a checkout on
// disk), else Stat (files fetched into memory, which are never links).
func lstat(fsys fs.FS, name string) (fs.FileInfo, error) {
	if l, ok := fsys.(fs.ReadLinkFS); ok {
		return l.Lstat(name)
	}
	return fs.Stat(fsys, name)
}

func (r reader) exists(n string) bool {
	st, err := lstat(r.fsys, r.name(n))
	return err == nil && st.Mode().IsRegular()
}

func (r reader) deps() map[string]bool {
	b, err := r.read("package.json")
	if err != nil {
		return nil
	}
	var pkg struct {
		Deps    map[string]any `json:"dependencies"`
		DevDeps map[string]any `json:"devDependencies"`
	}
	if json.Unmarshal(b, &pkg) != nil {
		return nil
	}
	out := map[string]bool{}
	for k := range pkg.Deps {
		out[k] = true
	}
	for k := range pkg.DevDeps {
		out[k] = true
	}
	return out
}

// phpServerRoot: a php-server run that names no document root serves
// public/. An embedded FrankenPHP did that by itself, so a run written for
// one says no --root; run from a bundle's folder it would serve the app's
// own files (its config, its .env). An app whose document root is its own
// folder (root .) is served from there as it is.
func phpServerRoot(run, root string) string {
	f := strings.Fields(run)
	if len(f) == 0 || f[0] != "php-server" || root == "." {
		return run
	}
	for _, a := range f[1:] {
		if a == "-r" || a == "--root" || strings.HasPrefix(a, "--root=") || strings.HasPrefix(a, "-r=") {
			return run
		}
	}
	return strings.Join(append([]string{"php-server", "--root", "public"}, f[1:]...), " ")
}

// requires says whether composer.json requires a package.
func (r reader) requires(pkg string) bool {
	b, err := r.read("composer.json")
	if err != nil {
		return false
	}
	var c struct {
		Require map[string]any `json:"require"`
	}
	return json.Unmarshal(b, &c) == nil && c.Require[pkg] != nil
}

func (r reader) hasScript(name string) bool {
	b, err := r.read("package.json")
	if err != nil {
		return false
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	return json.Unmarshal(b, &pkg) == nil && pkg.Scripts[name] != ""
}

// packageManager is the version in package.json's "packageManager":
// "<name>@<version>", or "".
func (r reader) packageManager(name string) string {
	b, err := r.read("package.json")
	if err != nil {
		return ""
	}
	var pkg struct {
		PackageManager string `json:"packageManager"`
	}
	if json.Unmarshal(b, &pkg) != nil {
		return ""
	}
	v, ok := strings.CutPrefix(pkg.PackageManager, name+"@")
	if !ok {
		return ""
	}
	v, _, _ = strings.Cut(v, "+") // a pinned hash after the version
	return v
}

func (r reader) firstLine(name string) string {
	b, err := r.read(name)
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(string(b), "\n")
	return strings.TrimSpace(line)
}

var (
	goToolchainRe = regexp.MustCompile(`(?m)^toolchain\s+go(\S+)\s*$`)
	goLineRe      = regexp.MustCompile(`(?m)^go\s+(\S+)\s*$`)
)

func (r reader) goVersion() (string, error) {
	m := r
	if r.gomod != "" {
		m = reader{fsys: r.fsys, root: r.gomod}
	}
	b, err := m.read("go.mod")
	if err != nil {
		return "", err
	}
	v := ""
	if m := goToolchainRe.FindSubmatch(b); m != nil {
		v = string(m[1])
	} else if m := goLineRe.FindSubmatch(b); m != nil {
		v = string(m[1])
	}
	if !versionRe.MatchString(v) {
		return "", fmt.Errorf("go.mod's Go version %q isn't a version", v)
	}
	return v, nil
}

// goModuleAbove says whether a go.mod is in a folder above the app's (a Go
// program in a folder of its repository's module, like cmd/x), noting the
// nearest's folder: it builds in its own folder, where go finds the module.
func (r *reader) goModuleAbove() bool {
	for d := r.root; d != "."; {
		d = path.Dir(d)
		if (reader{fsys: r.fsys, root: d}).exists("go.mod") {
			r.gomod = d
			return true
		}
	}
	return false
}

// checkUnsized refuses a process homeport.yaml gives a memory or cpu:
// homeport sizes each process itself, at the app's memory, which follows
// the app (raised when it runs out).
func checkUnsized(procs map[string]processConfig) error {
	for _, name := range slices.Sorted(maps.Keys(procs)) {
		if k := procs[name].sized; k != "" {
			return fmt.Errorf("%s: process %q: %s isn't set in homeport.yaml any more: homeport sizes each process itself, at the app's memory, which follows the app; remove memory and cpu from processes.%s",
				ConfigFile, name, k, name)
		}
	}
	return nil
}
