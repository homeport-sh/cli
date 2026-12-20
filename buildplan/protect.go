package buildplan

import (
	"fmt"
	"strings"

	"go.yaml.in/yaml/v3"
)

// maxProtect is how many paths homeport.yaml's protect may name; maxPath
// how long each may be (pathrule in homeport's engine, the same rules).
const (
	maxProtect = 20
	maxPath    = 128
)

// the host's own paths: never protected by an app
var reservedPaths = []string{"/_edge", "/.well-known", "/__homeport"}

// FileProtect is homeport.yaml's protect alone, checked: the paths the edge
// opens only to the app's team, each with everything under it ("/" is the
// whole app); nil when it names none (design/edge-protect.md in homeport
// cloud). The control plane reads it from the commit itself, never from a
// builder's plan: who may open a path is not the customer code's to say.
func FileProtect(b []byte) ([]string, error) {
	var cfg struct {
		Protect []string `yaml:"protect"`
	}
	if err := yaml.Unmarshal(b, &cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", ConfigFile, err)
	}
	if err := CheckProtect(cfg.Protect); err != nil {
		return nil, fmt.Errorf("%s: %w", ConfigFile, err)
	}
	if len(cfg.Protect) == 0 {
		return nil, nil
	}
	return cfg.Protect, nil
}

// CheckProtect says why paths can't be an app's protected paths, or nil.
func CheckProtect(paths []string) error {
	if len(paths) > maxProtect {
		return fmt.Errorf("protect: at most %d paths", maxProtect)
	}
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		if err := checkPath("protect path", p); err != nil {
			return err
		}
		if seen[p] {
			return fmt.Errorf("protect path %q: named twice", p)
		}
		seen[p] = true
	}
	return nil
}

// checkPath: p is a path rule homeport.yaml may name (protect): from the
// root, a segment at a time - letters, digits and . _ ~ -, never . or ..,
// no trailing / - at most maxPath bytes, none of the host's own. what names
// the key in the error.
func checkPath(what, p string) error {
	if p == "" || p[0] != '/' {
		return fmt.Errorf("%s %q: starts with /", what, p)
	}
	if len(p) > maxPath {
		return fmt.Errorf("%s %.40q...: at most %d bytes", what, p, maxPath)
	}
	if p == "/" {
		return nil
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == "" {
			return fmt.Errorf("%s %q: no empty segment or trailing /", what, p)
		}
		if seg == "." || seg == ".." {
			return fmt.Errorf("%s %q: no . or .. segment", what, p)
		}
		if strings.Trim(seg, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789._~-") != "" {
			return fmt.Errorf("%s %q: letters, digits and . _ ~ - only", what, p)
		}
	}
	for _, r := range reservedPaths {
		if under(p, r) {
			return fmt.Errorf("%s %q: %s is the host's", what, p, r)
		}
	}
	return nil
}

// under: path is rule, or under it on a segment boundary
func under(path, rule string) bool {
	return strings.HasPrefix(path, rule) && (len(path) == len(rule) || path[len(rule)] == '/')
}
