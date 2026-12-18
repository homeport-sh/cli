package buildplan_test

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/homeport-sh/cli/buildplan"
)

// member is a workspace: the root's files, and the member's at apps/web.
func member(root map[string]string, pkg string, files ...string) map[string]string {
	m := map[string]string{"apps/web/package.json": pkg}
	for k, v := range root {
		m[k] = v
	}
	for i := 0; i+1 < len(files); i += 2 {
		m["apps/web/"+files[i]] = files[i+1]
	}
	return m
}

const expressApp = `{"name":"web","scripts":{"start":"node server.js"},"dependencies":{"express":"^5"}}`

// A workspace member is an app: its workspace installs at the workspace's
// root - only what the member needs where the package manager can say so,
// else the whole workspace - and it builds and runs in its own folder.
func TestAWorkspaceMemberInstallsAtTheWorkspacesRoot(t *testing.T) {
	cases := map[string]struct {
		root            map[string]string
		pm, install     string
		prune, notPrune string
	}{
		"bun": {map[string]string{"package.json": `{"workspaces":["apps/*","packages/*"]}`, "bun.lock": bunLock},
			"bun", "(cd ../.. && bun install --frozen-lockfile --linker=hoisted --filter ./apps/web)",
			"bun install --frozen-lockfile --production --linker=hoisted --filter ./apps/web", ""},
		"npm": {map[string]string{"package.json": `{"workspaces":{"packages":["apps/*"]}}`, "package-lock.json": npmLock},
			"npm", "(cd ../.. && npm ci --workspace=apps/web --include-workspace-root)", "(cd ../.. && npm prune --omit=dev)", ""},
		"pnpm": {map[string]string{"package.json": `{}`, "pnpm-workspace.yaml": "packages:\n  - 'apps/*'\n", "pnpm-lock.yaml": "x"},
			"pnpm", "(cd ../.. && pnpm install --frozen-lockfile)", "(cd ../.. && pnpm prune --prod", ""},
		"yarn": {map[string]string{"package.json": `{"workspaces":["apps/web"]}`, "yarn.lock": "x"},
			"yarn", "(cd ../.. && yarn install --frozen-lockfile)", "(cd ../.. && yarn install --frozen-lockfile --production", ""},
		"yarn berry": {map[string]string{"package.json": `{"packageManager":"yarn@4.5.0","workspaces":["apps/**"]}`, "yarn.lock": "__metadata:\n"},
			"yarn", "(cd ../.. && YARN_NODE_LINKER=node-modules yarn install --immutable)", "(cd ../.. && yarn workspaces focus --all --production)", ""},
	}
	for name, c := range cases {
		p, err := buildplan.Detect(repo(member(c.root, expressApp)), buildplan.Settings{Root: "apps/web"})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if p.PackageManager != c.pm || p.Root != "apps/web" || !strings.HasSuffix(p.Install, c.install) || !strings.Contains(p.Command, c.prune) ||
			p.Kind != buildplan.Bundle || p.Framework != "Express" || p.Run != "--import ./.homeport/boot.mjs server.js" {
			t.Errorf("%s: %+v\ninstall: %s\ncommand: %s", name, p, p.Install, p.Command)
		}
		// the workspace's dependencies, hoisted to its root, ship with it
		if !strings.Contains(p.Command, "../../node_modules") {
			t.Errorf("%s: the workspace's node_modules aren't in the bundle: %s", name, p.Command)
		}
	}
}

// The workspace's root may be a folder of the repository, not its root.
func TestAWorkspaceInAFolder(t *testing.T) {
	files := map[string]string{"js/package.json": `{"workspaces":["apps/*"]}`, "js/bun.lock": bunLock,
		"js/apps/web/package.json": expressApp}
	p, err := buildplan.Detect(repo(files), buildplan.Settings{Root: "js/apps/web"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Install, "(cd ../.. && bun install --frozen-lockfile --linker=hoisted --filter ./apps/web)") {
		t.Errorf("%s", p.Install)
	}
}

// cloudtrain's shape: a Next.js app compiled by next-bun-compile, in a Bun
// workspace - a binary, built in the member's folder.
func TestACompiledWorkspaceMemberIsABinary(t *testing.T) {
	files := member(map[string]string{"package.json": `{"workspaces":["apps/*"]}`, "bun.lock": bunLock},
		`{"name":"web","scripts":{"build":"next build","start":"next start"},"dependencies":{"next":"16"},"devDependencies":{"next-bun-compile":"^2"}}`,
		"next.config.ts", "export default { adapterPath: \"next-bun-compile\" }\n")
	p, err := buildplan.Detect(repo(files), buildplan.Settings{Root: "apps/web"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != buildplan.Binary || p.Artifact != "server" || p.Command != "bun run build" ||
		p.Install != "(cd ../.. && bun install --frozen-lockfile --filter ./apps/web)" {
		t.Errorf("%+v", p)
	}
}

// A Vite member has an index.html: it's still a site its build makes, not
// plain HTML served as it is.
func TestAViteWorkspaceMemberIsBuilt(t *testing.T) {
	files := member(map[string]string{"package.json": `{"workspaces":["apps/*"]}`, "package-lock.json": npmLock},
		`{"name":"web","scripts":{"build":"vite build"},"devDependencies":{"vite":"^7"}}`, "index.html", "<html></html>")
	p, err := buildplan.Detect(repo(files), buildplan.Settings{Root: "apps/web"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != buildplan.Static || p.Artifact != "dist" || p.Framework != "Vite" || p.Command != "npm run build" ||
		!strings.HasSuffix(p.Install, "(cd ../.. && npm ci --workspace=apps/web --include-workspace-root)") {
		t.Errorf("%+v", p)
	}
}

// Next.js traces a workspace member's standalone server from the
// workspace's root: it's at .next/standalone/<member>/server.js.
func TestANextWorkspaceMembersStandaloneIsNested(t *testing.T) {
	files := member(map[string]string{"package.json": `{"workspaces":["apps/*"]}`, "bun.lock": bunLock},
		`{"name":"web","scripts":{"build":"next build","start":"next start"},"dependencies":{"next":"16"}}`)
	p, err := buildplan.Detect(repo(files), buildplan.Settings{Root: "apps/web"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(p.Run, " apps/web/server.js") || !strings.Contains(p.Command, "[ -f .next/standalone/apps/web/server.js ]") ||
		!strings.Contains(p.Command, buildplan.BundleDir+"/apps/web/.next/static") ||
		!strings.Contains(p.Command, "mkdir -p "+buildplan.BundleDir+"/apps/web/.next/cache && echo apps/web/.next/cache >> "+buildplan.BundleDir+"/.homeport/writable") ||
		!strings.Contains(p.Command, "{ [ ! -d "+buildplan.BundleDir+"/apps/web/.next/server/app ] || echo apps/web/.next/server/app >> "+buildplan.BundleDir+"/.homeport/writable; }") ||
		!strings.Contains(p.Command, "mkdir -p "+buildplan.BundleDir+"/apps/web/.next/server/route-cache && echo apps/web/.next/server/route-cache >> "+buildplan.BundleDir+"/.homeport/writable") {
		t.Errorf("run: %s\ncommand: %s", p.Run, p.Command)
	}
}

// A lockfile above whose workspaces don't take the folder in: said plainly.
func TestAFolderTheWorkspaceDoesntListIsRefused(t *testing.T) {
	for name, root := range map[string]map[string]string{
		"workspaces":          {"package.json": `{"workspaces":["packages/*"]}`, "bun.lock": bunLock},
		"no workspaces":       {"package.json": `{}`, "package-lock.json": npmLock},
		"pnpm":                {"package.json": `{}`, "pnpm-workspace.yaml": "packages:\n  - 'packages/*'\n", "pnpm-lock.yaml": "x"},
		"excluded":            {"package.json": `{"workspaces":["apps/*","!apps/web"]}`, "yarn.lock": "x"},
		"no package.json":     {"bun.lock": bunLock},
		"pnpm without a list": {"package.json": `{"workspaces":["apps/*"]}`, "pnpm-lock.yaml": "x"},
	} {
		_, err := buildplan.Detect(repo(member(root, expressApp)), buildplan.Settings{Root: "apps/web"})
		if err == nil || !strings.Contains(err.Error(), "workspace") || strings.Contains(err.Error(), "aren't supported") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The control plane reads a workspace's root files too: what tells it a
// folder is a member, and how the workspace installs.
func TestWorkspaceFilesAreTheRootsLockfilesAndLists(t *testing.T) {
	got := strings.Join(buildplan.WorkspaceFiles(), " ")
	for _, f := range []string{"package.json", "pnpm-workspace.yaml", "bun.lock", "package-lock.json", "pnpm-lock.yaml", "yarn.lock"} {
		if !strings.Contains(" "+got+" ", " "+f+" ") {
			t.Errorf("%s isn't read: %s", f, got)
		}
	}
}

// The plan's own install and bundle steps, run for real on a Bun workspace
// (Linux, as a builder): the member's workspace dependency, a link at the
// workspace's root, ships in the bundle as files.
func TestAWorkspaceMembersBundleHasItsWorkspaceDependencies(t *testing.T) {
	bun, err := exec.LookPath("bun")
	if err != nil {
		t.Skip("no bun")
	}
	dir := t.TempDir()
	write := func(name, body string) {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("package.json", `{"name":"root","private":true,"workspaces":["apps/*","packages/*"]}`)
	write("packages/ui/package.json", `{"name":"ui","version":"1.0.0","main":"index.js"}`)
	write("packages/ui/index.js", "module.exports = 'ui'\n")
	// no registry: only workspace dependencies on disk (express is only
	// what the plan reads, to see a Node server)
	write("apps/web/package.json", `{"name":"web","scripts":{"start":"node server.js","build":"echo built"},"dependencies":{"ui":"workspace:*"}}`)
	write("apps/web/server.js", "require('ui')\n")
	write("apps/other/package.json", `{"name":"other","dependencies":{"ui":"workspace:*"}}`)
	if out, err := exec.Command(bun, "install", "--cwd", dir).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	_ = os.RemoveAll(filepath.Join(dir, "node_modules"))
	files := map[string]string{}
	for _, f := range []string{"package.json", "bun.lock", "apps/web/package.json", "apps/other/package.json", "packages/ui/package.json"} {
		b, _ := os.ReadFile(filepath.Join(dir, f))
		files[f] = string(b)
	}
	files["apps/web/package.json"] = expressApp // what it's planned as: a Node server
	p, err := buildplan.Detect(repo(files), buildplan.Settings{Root: "apps/web"})
	if err != nil {
		t.Fatal(err)
	}
	steps := p.Command[strings.Index(p.Command, "rm -rf "+buildplan.BundleDir):strings.Index(p.Command, " && cp /usr/local/bin/")]
	out, err := shell(t, filepath.Join(dir, "apps/web"), p.Install+" && "+steps)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	b, err := os.ReadFile(filepath.Join(dir, "apps/web", buildplan.BundleDir, "node_modules/ui/index.js"))
	if err != nil || string(b) != "module.exports = 'ui'\n" {
		t.Fatalf("ui isn't in the bundle: %v %q\n%s", err, b, out)
	}
	if st, err := os.Lstat(filepath.Join(dir, "apps/web", buildplan.BundleDir, "node_modules/ui")); err != nil || st.Mode()&os.ModeSymlink != 0 {
		t.Errorf("ui is a link in the bundle: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "apps/web", buildplan.BundleDir, "node_modules/web")); err == nil {
		t.Errorf("the member is in its own bundle's node_modules")
	}
}

// rscKitApp is cloudtrain's and remorva's web app: rsc-kit, compiled to
// dist/app by its compile script.
func rscKitApp(name string) string {
	return `{"name":"` + name + `","type":"module","scripts":{"dev":"bun --bun vite","build":"bun --bun vite build","start":"bun .output/server/index.mjs",` +
		`"compile":"bun --bun vite build && bun build --compile --splitting --bytecode --format=esm --sourcemap .output/server/compile.mjs --outfile dist/app && rm -f dist/*.map"},` +
		`"dependencies":{"@rsc-kit/core":"^0.30.25","@repo/database":"*","react":"^19"},"devDependencies":{"vite":"^8","nitro":"3.0.260903-beta"}}`
}

// The repository's root of a workspace isn't an app: its apps are its
// members. With nothing said, the app is the member the root's build script
// builds, else the one member that's an app - planned as if its folder had
// been set, so the build runs there (cloudtrain, remorva).
func TestAWorkspacesRootBuildsItsApp(t *testing.T) {
	database := `{"name":"@repo/database","scripts":{"db:migrate":"bunx --bun drizzle-kit migrate"},"dependencies":{"drizzle-orm":"1","pg-boss":"12"}}`
	cases := map[string]struct {
		files                map[string]string
		root, framework, cmd string
		kind, artifact       string
	}{
		// cloudtrain today: the root's build names the member
		"cloudtrain": {map[string]string{
			"package.json": `{"name":"cloudtrain","packageManager":"bun@1.4.3","private":true,"scripts":{"dev":"bun --filter web-rsc-kit dev",` +
				`"build":"bun --filter web-rsc-kit compile","lint":"bun --filter web-rsc-kit lint:check"},"workspaces":["apps/*","packages/*"]}`,
			"bun.lock": bunLock, "apps/web-rsc-kit/package.json": rscKitApp("web-rsc-kit"), "packages/database/package.json": database,
			"packages/logger/package.json": `{"name":"@repo/logger","dependencies":{"pino":"9"}}`,
		}, "apps/web-rsc-kit", "rsc-kit", "bun run build", buildplan.Binary, "dist/app"},
		// remorva on homeport: the same, by bun run --filter
		"remorva": {map[string]string{
			"package.json": `{"name":"remorva","engines":{"bun":">=1.4"},"packageManager":"bun@1.4.3","private":true,` +
				`"scripts":{"dev":"bun --filter web-app dev","build":"bun run --filter web-app compile"},"workspaces":["apps/*","packages/*"]}`,
			"bun.lock": bunLock, "apps/web-app/package.json": rscKitApp("web-app"), "packages/database/package.json": database,
		}, "apps/web-app", "rsc-kit", "bun run build", buildplan.Binary, "dist/app"},
		// cloudtrain before rsc-kit: turbo builds every member, and one is
		// an app - the worker and the gateway have no framework and no build
		"turbo": {map[string]string{
			"package.json": `{"name":"cloudtrain","devDependencies":{"turbo":"^2.10.13"},"engines":{"node":">=18"},"packageManager":"bun@1.4.3",` +
				`"private":true,"scripts":{"build":"turbo run build","dev":"turbo run dev"},"workspaces":["apps/*","packages/*"]}`,
			"bun.lock": bunLock,
			"apps/web/package.json": `{"name":"web","type":"module","private":true,"scripts":{"dev":"next dev --port 3000","build":"next build","start":"next start"},` +
				`"dependencies":{"next":"16.1.0","@repo/database":"*"},"devDependencies":{"next-bun-compile":"^2"}}`,
			"apps/web/next.config.js":             "const nextConfig = { adapterPath: \"next-bun-compile\" };\nexport default nextConfig;\n",
			"apps/worker/package.json":            `{"name":"worker","scripts":{"dev":"bun --watch src/index.ts","start":"bun src/index.ts"},"dependencies":{"pg-boss":"12"}}`,
			"apps/discord-gateway/package.json":   `{"name":"discord-gateway","scripts":{"start":"bun src/index.ts"},"dependencies":{"@repo/logger":"*"}}`,
			"packages/database/package.json":      database,
			"packages/eslint-config/package.json": `{"name":"@repo/eslint-config"}`,
		}, "apps/web", "Next.js", "bun run build", buildplan.Binary, "server"},
		// a pnpm workspace, filtered by path
		"pnpm": {map[string]string{
			"package.json": `{"name":"root","scripts":{"build":"pnpm --filter ./apps/site build"}}`, "pnpm-lock.yaml": "x",
			"pnpm-workspace.yaml":    "packages:\n  - 'apps/*'\n",
			"apps/site/package.json": `{"name":"site","scripts":{"build":"vite build"},"devDependencies":{"vite":"^7"}}`,
			"apps/api/package.json":  expressApp,
		}, "apps/site", "Vite", "pnpm run build", buildplan.Static, "dist"},
		// npm, by its --workspace
		"npm": {map[string]string{
			"package.json": `{"name":"root","workspaces":["apps/*"],"scripts":{"build":"npm run build --workspace=apps/api"}}`, "package-lock.json": npmLock,
			"apps/api/package.json":  `{"name":"api","scripts":{"build":"tsc","start":"node server.js"},"dependencies":{"express":"^5"}}`,
			"apps/site/package.json": `{"name":"site","scripts":{"build":"vite build"},"devDependencies":{"vite":"^7"}}`,
		}, "apps/api", "Express", "npm run build", buildplan.Bundle, buildplan.BundleDir},
	}
	for name, c := range cases {
		p, err := buildplan.Detect(repo(c.files), buildplan.Settings{})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if p.Root != c.root || p.Framework != c.framework || p.Kind != c.kind || p.Artifact != c.artifact || !strings.HasPrefix(p.Build, c.cmd) ||
			!strings.Contains(p.Install, "(cd ../..") {
			t.Errorf("%s: %+v", name, p)
		}
		if !slices.ContainsFunc(p.Warnings, func(w string) bool { return strings.Contains(w, c.root) }) {
			t.Errorf("%s: the plan doesn't say it chose %s: %q", name, c.root, p.Warnings)
		}
	}
}

// A script other than build that the root runs in the member is the
// member's build.
func TestAWorkspacesRootRunsTheMembersScript(t *testing.T) {
	files := map[string]string{
		"package.json": `{"workspaces":["apps/*"],"scripts":{"build":"bun --filter api compile"}}`, "bun.lock": bunLock,
		"apps/api/package.json": `{"name":"api","scripts":{"build":"tsc","compile":"bun build --compile src/index.ts --outfile dist/api"}}`,
	}
	p := detect(t, files, buildplan.Settings{})
	if p.Root != "apps/api" || p.Kind != buildplan.Binary || p.Artifact != "dist/api" || p.Command != "bun run compile" {
		t.Errorf("%+v", p)
	}
}

// When nothing says which member, and more than one is an app, it's
// refused naming them; none, and it says there's no app.
func TestAWorkspacesRootWithManyAppsIsRefused(t *testing.T) {
	root := map[string]string{"package.json": `{"workspaces":["apps/*","packages/*"],"scripts":{"build":"turbo run build"}}`, "bun.lock": bunLock}
	many := maps.Clone(root)
	many["apps/web/package.json"] = `{"name":"web","scripts":{"build":"next build","start":"next start"},"dependencies":{"next":"16"}}`
	many["apps/admin/package.json"] = `{"name":"admin","scripts":{"build":"vite build"},"devDependencies":{"vite":"^7"}}`
	many["packages/ui/package.json"] = `{"name":"ui"}`
	_, err := buildplan.Detect(repo(many), buildplan.Settings{})
	if err == nil || !strings.Contains(err.Error(), "apps/admin, apps/web") || !strings.Contains(err.Error(), "root directory") {
		t.Errorf("%v", err)
	}
	none := maps.Clone(root)
	none["packages/ui/package.json"] = `{"name":"ui"}`
	_, err = buildplan.Detect(repo(none), buildplan.Settings{})
	if err == nil || !strings.Contains(err.Error(), "workspace") || !strings.Contains(err.Error(), "root directory") {
		t.Errorf("%v", err)
	}
	// a member the root names that isn't there
	gone := maps.Clone(root)
	gone["package.json"] = `{"workspaces":["apps/*"],"scripts":{"build":"bun --filter web build"}}`
	_, err = buildplan.Detect(repo(gone), buildplan.Settings{})
	if err == nil || !strings.Contains(err.Error(), `"web"`) {
		t.Errorf("%v", err)
	}
}

// A root that's an app itself, or that the person (or homeport.yaml) said
// how to build, is planned as it was.
func TestAWorkspacesRootThatsSaidIsItsOwnApp(t *testing.T) {
	ws := `"workspaces":["apps/*"]`
	web := `{"name":"web","scripts":{"build":"next build","start":"next start"},"dependencies":{"next":"16"}}`
	app := detect(t, map[string]string{"package.json": `{` + ws + `,"scripts":{"build":"next build","start":"next start"},"dependencies":{"next":"16"}}`,
		"bun.lock": bunLock, "apps/web/package.json": web}, buildplan.Settings{})
	if app.Root != "" || app.Framework != "Next.js" {
		t.Errorf("an app at the root: %+v", app)
	}
	root := map[string]string{"package.json": `{` + ws + `,"scripts":{"build":"turbo run build"}}`, "bun.lock": bunLock, "apps/web/package.json": web}
	said := detect(t, root, buildplan.Settings{Command: "cd apps/web && bun run build", Output: "apps/web/server"})
	if said.Root != "" || said.Artifact != "apps/web/server" {
		t.Errorf("settings: %+v", said)
	}
	yaml := maps.Clone(root)
	yaml["homeport.yaml"] = "build:\n  command: cd apps/web && bun run build\n  artifact: apps/web/server\n"
	if p := detect(t, yaml, buildplan.Settings{}); p.Root != "" || p.Artifact != "apps/web/server" {
		t.Errorf("homeport.yaml: %+v", p)
	}
}

// The variables homeport sets are the app's: the member's, at a workspace's
// root.
func TestAWorkspacesRootsManagedVarsAreItsApps(t *testing.T) {
	files := map[string]string{
		"package.json": `{"workspaces":["apps/*"],"scripts":{"build":"bun --filter web-app compile"}}`, "bun.lock": bunLock,
		"apps/web-app/package.json": rscKitApp("web-app"),
	}
	var names []string
	for _, m := range buildplan.ManagedVars(repo(files), buildplan.Settings{}) {
		names = append(names, m.Name)
	}
	if !slices.Contains(names, "RSC_SIGNING_SECRET") || !slices.Contains(names, "APP_URL") {
		t.Errorf("%q", names)
	}
}

// A workspace's root with how it builds said - cloudtrain's settings, cd'ing
// into its member - is planned as it was, but the app is still the member:
// detection (its queue, its release command) reads the app's folder, so the
// plan suggests the member as the root directory. The member is the one the
// output is in, else the one the root's build script builds.
func TestAWorkspacesRootThatsSaidSuggestsItsApp(t *testing.T) {
	files := map[string]string{
		"package.json": `{"name":"cloudtrain","workspaces":["apps/*","packages/*"],"scripts":{"build":"bun --filter web-rsc-kit compile"}}`,
		"bun.lock":     bunLock, "apps/web-rsc-kit/package.json": rscKitApp("web-rsc-kit"),
		"packages/logger/package.json": `{"name":"@repo/logger","dependencies":{"pino":"9"}}`,
	}
	for name, s := range map[string]buildplan.Settings{
		"its output": {Install: "bun install --frozen-lockfile", Command: "cd apps/web-rsc-kit && SKIP_ENV_VALIDATION=1 bun run compile",
			Output: "apps/web-rsc-kit/dist/app", Kind: buildplan.Binary},
		"the root's build script": {Command: "bun run build", Kind: buildplan.Binary},
	} {
		p := detect(t, files, s)
		if p.Root != "" || p.SuggestedRoot != "apps/web-rsc-kit" {
			t.Errorf("%s: root %q, suggested %q", name, p.Root, p.SuggestedRoot)
		}
		if !slices.ContainsFunc(p.Warnings, func(w string) bool {
			return strings.Contains(w, "apps/web-rsc-kit") && strings.Contains(w, "root directory")
		}) {
			t.Errorf("%s: no warning suggests the member: %q", name, p.Warnings)
		}
	}

	// an app at the root, or the member set as the root: nothing to suggest
	app := map[string]string{"package.json": `{"workspaces":["apps/*"],"scripts":{"build":"next build","start":"next start"},"dependencies":{"next":"16"}}`,
		"bun.lock": bunLock, "apps/web/package.json": `{"name":"web","scripts":{"build":"next build","start":"next start"},"dependencies":{"next":"16"}}`}
	if p := detect(t, app, buildplan.Settings{Command: "bun run build"}); p.SuggestedRoot != "" {
		t.Errorf("an app at the root: %q", p.SuggestedRoot)
	}
	if p := detect(t, files, buildplan.Settings{Root: "apps/web-rsc-kit", Command: "bun run compile"}); p.SuggestedRoot != "" {
		t.Errorf("the member as the root: %q", p.SuggestedRoot)
	}
}

// A workspace's root whose scripts go into one member - `cd Frontend && npm
// run start` (v0's exports), or `npm run start -w <member>` when the build
// builds them all - builds that member, as if its folder had been set.
func TestAWorkspacesRootStartingAMemberBuildsIt(t *testing.T) {
	cases := map[string]struct {
		files           map[string]string
		root, framework string
	}{
		"cd into it": {map[string]string{
			"package.json":          `{"name":"root","workspaces":["Frontend"],"scripts":{"dev":"cd Frontend && npm run dev","build":"cd Frontend && npm run build","start":"cd Frontend && npm run start"}}`,
			"package-lock.json":     npmLock,
			"Frontend/package.json": `{"name":"my-v0-project","scripts":{"build":"next build","start":"next start"},"dependencies":{"next":"16"}}`,
		}, "Frontend", "Next.js"},
		"its start names it": {map[string]string{
			"package.json":          `{"name":"mfc","workspaces":["apps/web","server"],"scripts":{"build":"npm run build -w @mfc/web && npm run build -w @mfc/server","start":"npm run start -w @mfc/server"}}`,
			"package-lock.json":     npmLock,
			"apps/web/package.json": `{"name":"@mfc/web","scripts":{"build":"vite build"},"devDependencies":{"vite":"^7"}}`,
			"server/package.json":   `{"name":"@mfc/server","scripts":{"build":"tsc","start":"node dist/index.js"},"dependencies":{"express":"^5"}}`,
		}, "server", "Express"},
	}
	for name, c := range cases {
		p, err := buildplan.Detect(repo(c.files), buildplan.Settings{})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if p.Root != c.root || p.Framework != c.framework {
			t.Errorf("%s: %+v", name, p)
		}
		if !slices.ContainsFunc(p.Warnings, func(w string) bool { return strings.Contains(w, c.root) }) {
			t.Errorf("%s: the plan doesn't say it chose %s: %q", name, c.root, p.Warnings)
		}
	}
}
