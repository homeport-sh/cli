package buildplan

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Inertia's SSR is the app's to have: a Vite config with an ssr entry (the
// starter kits' default) or a build:ssr script doesn't mean the build made
// an SSR bundle. With none of bootstrap/ssr/ssr.js, app.js, ssr.mjs or
// app.mjs, the build goes on and pages render in the browser - nothing runs
// beside the web - saying so, instead of failing (eats, 2026-11-29).
func TestNoSSRBundleBuildsWithoutSSR(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command("sh", "-c", "set -e; "+ssrAssemble(".homeport-bundle", ssr{rt: "node", version: "24.21.0"}))
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("no SSR bundle failed the build: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "pages render in the browser") {
		t.Errorf("didn't say why there's no SSR: %s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, ".homeport-bundle/.homeport/beside")); !os.IsNotExist(err) {
		t.Errorf("something runs beside the web: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".homeport-bundle/.homeport/wrap")); err != nil {
		t.Errorf("no wrap: %v", err)
	}
}
