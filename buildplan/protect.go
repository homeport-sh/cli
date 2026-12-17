package buildplan

import (
	"fmt"

	"go.yaml.in/yaml/v3"
)

// maxProtect is how many paths homeport.yaml's protect may name.
const maxProtect = 20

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
