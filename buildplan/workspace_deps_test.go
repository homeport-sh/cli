package buildplan_test

import (
	"strings"
	"testing"

	"github.com/homeport-sh/cli/buildplan"
)

// shared is a workspace whose app (apps/web) uses @mono/format, which uses
// @mono/core: both compiled, so both build first - core, then format.
func shared(root map[string]string, app string) map[string]string {
	files := member(root, app)
	files["packages/format/package.json"] = `{"name":"@mono/format","scripts":{"build":"tsc"},"dependencies":{"@mono/core":"workspace:*"}}`
	files["packages/core/package.json"] = `{"name":"@mono/core","scripts":{"build":"tsc"}}`
	// a package the app doesn't use isn't built
	files["packages/unused/package.json"] = `{"name":"@mono/unused","scripts":{"build":"tsc"}}`
	return files
}

const sharedApp = `{"name":"web","scripts":{"build":"tsc","start":"node server.js"},"dependencies":{"express":"^5","@mono/format":"workspace:*"}}`

// A workspace member's build first builds the workspace packages it uses,
// at the workspace's root, in a subshell: the app's own build runs after,
// in its folder.
func TestAWorkspaceMemberBuildsThePackagesItUses(t *testing.T) {
	pnpmRoot := map[string]string{"package.json": `{"name":"root"}`, "pnpm-workspace.yaml": "packages:\n  - 'apps/*'\n  - 'packages/*'\n", "pnpm-lock.yaml": "x"}
	cases := map[string]struct {
		root        map[string]string
		step, build string
	}{
		"bun": {map[string]string{"package.json": `{"workspaces":["apps/*","packages/*"]}`, "bun.lock": bunLock},
			"(cd ../.. && bun run --filter @mono/core build && bun run --filter @mono/format build)", "bun run build"},
		"npm": {map[string]string{"package.json": `{"workspaces":["apps/*","packages/*"]}`, "package-lock.json": npmLock},
			"(cd ../.. && npm run build --if-present -w @mono/core && npm run build --if-present -w @mono/format)", "npm run build"},
		"yarn": {map[string]string{"package.json": `{"workspaces":["apps/*","packages/*"]}`, "yarn.lock": "x"},
			"(cd ../.. && yarn workspace @mono/core run build && yarn workspace @mono/format run build)", "yarn run build"},
		"pnpm": {pnpmRoot, `(cd ../.. && pnpm --filter "web^..." run --if-present build)`, "pnpm run build"},
		"turbo": {map[string]string{"package.json": `{"name":"root","packageManager":"pnpm@10.20.0","devDependencies":{"turbo":"^2"}}`, "turbo.json": `{"tasks":{"build":{"dependsOn":["^build"]}}}`,
			"pnpm-workspace.yaml": "packages:\n  - 'apps/*'\n  - 'packages/*'\n", "pnpm-lock.yaml": "x"},
			"(cd ../.. && pnpm exec turbo run build --filter=web^... --env-mode=loose)", "pnpm run build"},
		"turbo on bun": {map[string]string{"package.json": `{"workspaces":["apps/*","packages/*"],"packageManager":"bun@1.4.3","devDependencies":{"turbo":"^2"}}`,
			"turbo.json": `{"tasks":{"build":{"dependsOn":["^build"]}}}`, "bun.lock": bunLock},
			"(cd ../.. && bunx turbo run build --filter=web^... --env-mode=loose)", "bun run build"},
	}
	for name, c := range cases {
		p, err := buildplan.Detect(repo(shared(c.root, sharedApp)), buildplan.Settings{Root: "apps/web"})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !strings.HasSuffix(p.Build, c.step+" && "+c.build) || strings.Contains(p.Build, "unused") {
			t.Errorf("%s: build: %s\nwant it to end: %s && %s", name, p.Build, c.step, c.build)
		}
		if !strings.Contains(p.Command, c.step+" && "+c.build) {
			t.Errorf("%s: command: %.200s", name, p.Command)
		}
	}
}

// Next.js keeps its standalone default on its own build, after the
// packages' step.
func TestANextWorkspaceMemberBuildsItsPackagesFirst(t *testing.T) {
	files := shared(map[string]string{"package.json": `{"name":"root","packageManager":"pnpm@10.20.0","devDependencies":{"turbo":"^2"}}`, "turbo.json": `{}`,
		"pnpm-workspace.yaml": "packages:\n  - 'apps/*'\n  - 'packages/*'\n", "pnpm-lock.yaml": "x"},
		`{"name":"web","scripts":{"build":"next build","start":"next start"},"dependencies":{"next":"16","@mono/format":"workspace:*"}}`)
	p := detect(t, files, buildplan.Settings{Root: "apps/web"})
	want := "(cd ../.. && pnpm exec turbo run build --filter=web^... --env-mode=loose) && NEXT_PRIVATE_STANDALONE=1 pnpm run build"
	if !strings.HasSuffix(p.Build, want) {
		t.Errorf("build: %s\nwant: %s", p.Build, want)
	}
}

// A site member builds its packages first too.
func TestASiteWorkspaceMemberBuildsItsPackagesFirst(t *testing.T) {
	files := shared(map[string]string{"package.json": `{"workspaces":["apps/*","packages/*"]}`, "package-lock.json": npmLock},
		`{"name":"web","scripts":{"build":"vite build"},"dependencies":{"@mono/format":"*"},"devDependencies":{"vite":"^7"}}`)
	p := detect(t, files, buildplan.Settings{Root: "apps/web"})
	want := "(cd ../.. && npm run build --if-present -w @mono/core && npm run build --if-present -w @mono/format) && npm run build"
	if p.Kind != buildplan.Static || p.Build != want {
		t.Errorf("%s: build: %s\nwant: %s", p.Kind, p.Build, want)
	}
}

// Packages with nothing to build - shipped as source - add no step.
func TestAWorkspaceMembersSourcePackagesAddNoStep(t *testing.T) {
	for name, root := range map[string]map[string]string{
		"bun":  {"package.json": `{"workspaces":["apps/*","packages/*"]}`, "bun.lock": bunLock},
		"pnpm": {"package.json": `{"name":"root"}`, "pnpm-workspace.yaml": "packages:\n  - 'apps/*'\n  - 'packages/*'\n", "pnpm-lock.yaml": "x"},
		"turbo": {"package.json": `{"name":"root","packageManager":"pnpm@10.20.0","devDependencies":{"turbo":"^2"}}`, "turbo.json": `{}`,
			"pnpm-workspace.yaml": "packages:\n  - 'apps/*'\n  - 'packages/*'\n", "pnpm-lock.yaml": "x"},
	} {
		files := member(root, sharedApp)
		files["packages/format/package.json"] = `{"name":"@mono/format","main":"src/index.ts","dependencies":{"@mono/core":"workspace:*"}}`
		files["packages/core/package.json"] = `{"name":"@mono/core","scripts":{"lint":"eslint ."}}`
		p := detect(t, files, buildplan.Settings{Root: "apps/web"})
		if strings.Contains(p.Build, "cd ../..") || !strings.HasSuffix(p.Build, " build") {
			t.Errorf("%s: build: %s", name, p.Build)
		}
	}
}

// An app that isn't a workspace member builds as it did: a dependency's
// name is just a dependency.
func TestAnAppOutsideAWorkspaceBuildsAsItDid(t *testing.T) {
	files := map[string]string{"package.json": sharedApp, "bun.lock": bunLock,
		"packages/format/package.json": `{"name":"@mono/format","scripts":{"build":"tsc"}}`}
	p := detect(t, files, buildplan.Settings{})
	if p.Build != "bun run build" {
		t.Errorf("build: %s", p.Build)
	}
}

// Turborepo 2 runs only where the root says its package manager: without
// it, the package manager builds them.
func TestATurborepoThatDoesntSayItsPackageManagerBuildsWithIt(t *testing.T) {
	ws := "packages:\n  - 'apps/*'\n  - 'packages/*'\n"
	for name, c := range map[string]struct{ pkg, step string }{
		"none": {`{"name":"root","devDependencies":{"turbo":"^2"}}`, `(cd ../.. && pnpm --filter "web^..." run --if-present build)`},
		"devEngines": {`{"name":"root","devEngines":{"packageManager":{"name":"pnpm","version":"10.20.0"}},"devDependencies":{"turbo":"^2"}}`,
			"(cd ../.. && pnpm exec turbo run build --filter=web^... --env-mode=loose)"},
	} {
		files := shared(map[string]string{"package.json": c.pkg, "turbo.json": `{}`, "pnpm-workspace.yaml": ws, "pnpm-lock.yaml": "x"}, sharedApp)
		p := detect(t, files, buildplan.Settings{Root: "apps/web"})
		if !strings.HasPrefix(p.Build, c.step+" && ") {
			t.Errorf("%s: build: %s\nwant: %s", name, p.Build, c.step)
		}
	}
}
