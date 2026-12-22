package buildplan

import (
	"io"
	"io/fs"
	"regexp"
	"slices"

	"github.com/homeport-sh/cli/envfile"
)

// Framework-managed variables (design/build-variables.md in homeport
// cloud): what a framework needs the same on every build and every copy of
// an app - an action encryption key above all - which nobody sets by
// hand, so homeport sets them for each environment. And a framework's
// defaults that assume one machine with a disk it keeps, where homeport's
// copies share nothing.

// How a managed variable's value is made.
const (
	// MakeKey: 32 random bytes, standard base64 (an AES-256 key for
	// Next.js, @vitejs/plugin-rsc and Astro; an HMAC secret for rsc-kit),
	// made once per environment and kept.
	MakeKey = "key"
	// MakeRelease: the deploy's release name, made for each build and
	// never kept.
	MakeRelease = "release"
	// MakeValue: Value, a default added where the app has none of its own,
	// and kept.
	MakeValue = "value"
	// MakeURL: the environment's address as https://<host>, which only a
	// control plane knows (its primary domain, else its own name there):
	// added where the app has none of its own, and changed with the
	// address while the value is still the one homeport set.
	MakeURL = "url"
	// MakeReference: Value, a reference to another of the app's variables
	// (${{NAME}}), added where the app has none of its own and kept: it's
	// that variable's value wherever it's delivered. A control plane adds it
	// only where the app has what it names (an internal app has no APP_URL).
	MakeReference = "reference"
)

// ManagedVar is one variable homeport sets for an app.
type ManagedVar struct {
	Name string
	// Make is how its value is made: MakeKey, MakeRelease, MakeValue,
	// MakeURL or MakeReference.
	Make string
	// Value is MakeValue's value, or MakeReference's reference ("" for the
	// others).
	Value string
	// Available is who sees it.
	Available envfile.Availability
	// Fixed: its availability can't be changed, even on a value of the
	// person's own under the name (another breaks the framework).
	Fixed bool
	// Previous is where a rotation keeps the value before it, so what was
	// signed with it still checks ("" when nothing reads one).
	Previous string
	// Why it's set, for a person: one line.
	Why string
}

// Secret says whether its value is kept hidden: a key homeport makes is a
// secret; a default or a URL is shown as it is.
func (m ManagedVar) Secret() bool { return m.Make == MakeKey }

var managed = []ManagedVar{
	{Name: "APP_URL", Make: MakeURL, Available: envfile.Build,
		Why: "The address the app's links, redirects and emails use: the environment's primary domain, or its homeport.run address when it has none"},
	{Name: "ASTRO_KEY", Make: MakeKey, Available: envfile.BuildOnly,
		Why: "Astro server islands: the same key on every build keeps pages cached from one build working with the next"},
	{Name: "BETTER_AUTH_SECRET", Make: MakeKey, Available: envfile.Build,
		Why: "Better Auth: signs and encrypts sessions, the same on every copy of the app, so sign-ins last across deploys and failovers"},
	{Name: "BETTER_AUTH_URL", Make: MakeReference, Value: "${{APP_URL}}", Available: envfile.Runtime,
		Why: "Better Auth: the address its sign-in links and callbacks use, and the origin it trusts - the app's own APP_URL"},
	{Name: "LOG_CHANNEL", Make: MakeValue, Value: "stderr", Available: envfile.Runtime,
		Why: "Laravel: logs to the app's own output, so homeport's logs show them (a log file in a copy is lost with it)"},
	{Name: "NEXT_DEPLOYMENT_ID", Make: MakeRelease, Available: envfile.BuildOnly, Fixed: true,
		Why: "Next.js: tells deploys apart, so a page from an older deploy reloads instead of failing; set for each deploy"},
	{Name: "NEXT_SERVER_ACTIONS_ENCRYPTION_KEY", Make: MakeKey, Available: envfile.Build, Fixed: true,
		Why: "Next.js server actions: the same key on every build keeps forms in open tabs working across deploys"},
	{Name: "OCTANE_SERVER", Make: MakeValue, Value: "frankenphp", Available: envfile.Runtime,
		Why: "Laravel Octane: it runs on FrankenPHP here, the only server homeport has (Octane's own default is roadrunner)"},
	{Name: "RSC_ACTION_ENCRYPTION_KEY", Make: MakeKey, Available: envfile.Build, Fixed: true,
		Why: "React server actions (@vitejs/plugin-rsc): the same key on every build keeps forms in open tabs working across deploys. " +
			"rsc-kit reads it; another framework needs rsc({ defineEncryptionKey: \"process.env.RSC_ACTION_ENCRYPTION_KEY\" })"},
	{Name: "RSC_SIGNING_SECRET", Make: MakeKey, Available: envfile.Runtime, Previous: "RSC_SIGNING_SECRET_PREVIOUS",
		Why: "rsc-kit: signs what a page watches for changes, the same on every copy of the app"},
	{Name: "RSC_TRUST_FORWARDED", Make: MakeValue, Value: "1", Available: envfile.Runtime,
		Why: "rsc-kit: trusts the one proxy in front of the app, homeport's, so requestClientIp() is the visitor's address"},
}

// Managed is homeport's entry for a name, whatever the app: how a control
// plane tells a name's rules (a fixed availability) from a person's own.
func Managed(name string) (ManagedVar, bool) {
	i := slices.IndexFunc(managed, func(m ManagedVar) bool { return m.Name == name })
	if i < 0 {
		return ManagedVar{}, false
	}
	return managed[i], true
}

// ManagedNames are every name homeport may set, sorted.
func ManagedNames() []string {
	out := make([]string, len(managed))
	for i, m := range managed {
		out[i] = m.Name
	}
	return out
}

// pluginRSC is @vitejs/plugin-rsc named in a lockfile, as each package
// manager writes it: "@vitejs/plugin-rsc": (bun.lock), node_modules/... "
// (package-lock.json), '@vitejs/plugin-rsc@0.5.38': (pnpm),
// "@vitejs/plugin-rsc@^0.5.38": (Yarn); not another package it begins.
var pluginRSC = regexp.MustCompile(`@vitejs/plugin-rsc(?:["'@:\s]|$)`)

var (
	rscKitCallRe = regexp.MustCompile(`\brscKit\s*\(`)
	rscExportRe  = regexp.MustCompile("\\boutput\\s*:\\s*['\"`]export['\"`]")
)

// maxLockfile is the most of a lockfile read to find a package: far more
// than detection's 1 MiB, since a large app's lockfile is several.
const maxLockfile = 64 << 20

// ManagedVars are the variables homeport sets for the app in fsys (a
// repository), at s's root, sorted by name: told from its package.json and
// its lockfile (its workspace's, for a member), so a framework that depends
// on @vitejs/plugin-rsc counts too; Laravel's from its composer.json (its
// log channel, and its Octane server when it's served through Octane); and every app's URL, which a control plane fills
// in. A static site gets its URL alone: nothing runs to read the rest.
func ManagedVars(fsys fs.FS, s Settings) []ManagedVar {
	r := reader{fsys: fsys, root: "."}
	if s.Root != "" {
		r.root = clean(s.Root)
	} else if a, _ := r.workspaceApp(); a != nil && !r.exists(ConfigFile) {
		r.root = a.dir // a workspace's root: its app's (workspace.go)
	}
	// every app has its address, whatever it runs (an internal app has none:
	// the control plane sets nothing then)
	want := map[string]bool{"APP_URL": true}
	// what the plan says it runs, so the two never disagree; a repository
	// detection can't read is taken as JavaScript, as before
	p, err := Detect(fsys, s)
	if r.requires("laravel/framework") {
		want["LOG_CHANNEL"] = true
		// served through Octane as the plan decides
		if err == nil && p.Octane {
			want["OCTANE_SERVER"] = true
		}
	}
	// a JavaScript framework's keys only for an app that runs JavaScript:
	// a Laravel or Go app's package.json builds its assets, and nothing of it
	// runs beside the app (homeport runs no backend beside a renderer). None
	// for a static site, which runs no server to read them
	if deps := r.deps(); deps != nil && (err != nil || !otherRuntime(p.Toolchain) && p.Kind != Static) && !r.rscExport(deps) {
		r.jsManaged(deps, want)
	}
	var out []ManagedVar
	for _, m := range managed {
		if want[m.Name] {
			out = append(out, m)
		}
	}
	return out
}

// otherRuntime: a toolchain whose app runs no JavaScript of its own.
func otherRuntime(toolchain string) bool {
	switch toolchain {
	case "go", "php", "python", "rust":
		return true
	}
	return false
}

// jsManaged adds to want what a JavaScript app's deps and lockfile ask for.
func (r reader) jsManaged(deps map[string]bool, want map[string]bool) {
	if !r.hasLockfile() {
		if w, err := r.findWorkspace(); err == nil {
			r.ws = w
		}
	}
	if deps["next"] {
		want["NEXT_SERVER_ACTIONS_ENCRYPTION_KEY"], want["NEXT_DEPLOYMENT_ID"] = true, true
	}
	if deps["@vitejs/plugin-rsc"] || r.lock().lockfileNames(pluginRSC) {
		want["RSC_ACTION_ENCRYPTION_KEY"] = true
	}
	if deps["@rsc-kit/core"] {
		// homeport's proxy writes the visitor's address as the whole
		// X-Forwarded-For (overwriting a visitor's own): one hop to trust
		want["RSC_SIGNING_SECRET"], want["RSC_TRUST_FORWARDED"] = true, true
	}
	if deps["better-auth"] {
		want["BETTER_AUTH_SECRET"], want["BETTER_AUTH_URL"] = true, true
	}
	if deps["astro"] && r.astroServerOutput() {
		want["ASTRO_KEY"] = true
	}
}

// rscExport: an rsc-kit app whose config makes a static export, in its
// rscKit() call. Its plan can't say so (RSCKit: the build decides), and the
// build's marker comes after its variables.
func (r reader) rscExport(deps map[string]bool) bool {
	return deps["@rsc-kit/core"] && slices.ContainsFunc(viteConfigs, func(f string) bool {
		b, err := r.read(f)
		return err == nil && rscExportRe.Match(callText(b, rscKitCallRe))
	})
}

// lockfileNames says whether any of the folder's lockfiles matches re.
func (r reader) lockfileNames(re *regexp.Regexp) bool {
	for _, l := range lockfiles {
		p := r.name(l.file)
		st, err := lstat(r.fsys, p)
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		f, err := r.fsys.Open(p)
		if err != nil {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(f, maxLockfile))
		f.Close()
		if err == nil && re.Match(b) {
			return true
		}
	}
	return false
}

// astroServerOutput: an Astro config that renders on a server (an output
// of server or hybrid, or an adapter).
func (r reader) astroServerOutput() bool {
	for _, f := range []string{"astro.config.mjs", "astro.config.ts", "astro.config.js", "astro.config.mts"} {
		if b, err := r.read(f); err == nil && astroServer.Match(b) {
			return true
		}
	}
	return false
}
