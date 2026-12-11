package buildplan

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// A PHP app - Laravel, or plain PHP with no framework - ships as a bundle:
// its files, installed (composer, when it has a composer.json; front-end
// assets, when it builds any), and at their top homeport's FrankenPHP as
// bin, built once on the FrankenPHP base: nothing is compiled per app. The
// bundle's own web config serves its document root (frankenphp-bundle,
// images/frankenphp in homeport's repository). What only Laravel needs -
// its caches, Inertia's SSR, Reverb, Octane, its queue - is laravel.go's.

// phpApp: a composer.json says it's a PHP app; so does an index.php, at its
// top or in public/, where nothing says it's another toolchain's (a Go or
// Rust app, a Python one, with a PHP file in it).
func (r reader) phpApp() bool {
	if r.exists("composer.json") {
		return true
	}
	if !r.exists("index.php") && !r.exists("public/index.php") {
		return false
	}
	return !r.exists("go.mod") && !r.exists("Cargo.toml") && !r.python()
}

// phpDocRoot: the folder the web serves, in the app's - public/ when it has
// public/index.php (Laravel's, and many a plain app's), else its own folder
// (.) when its index.php is at its top. frankenphp-bundle serves public/
// unless told otherwise, and from any root never serves what isn't the
// site's: composer's files, vendor/, dotfiles, homeport.yaml, php.ini.
func (r reader) phpDocRoot() string {
	if !r.exists("public/index.php") && r.exists("index.php") {
		return "."
	}
	return "public"
}

// php plans a PHP app: on homeport's FrankenPHP base, where FrankenPHP is
// built already. With a composer.json the platform check comes first
// (seconds), then composer; then the front-end assets if the app builds
// any, and the app is bundled with that FrankenPHP. An rsc-kit renderer
// beside it (pair, backend.go) renders its pages instead of Inertia.
func (r reader) php(p *Plan, cfg fileConfig, s Settings, pair bool) error {
	composer := r.exists("composer.json")
	if composer && !r.exists("composer.lock") {
		return errors.New("composer.json without composer.lock: commit the lockfile, so the build installs what you tested")
	}
	line, why, err := r.phpVersion()
	if err != nil {
		return err
	}
	p.Toolchain, p.Image, p.Framework, p.phpRoot = "php", phpImage(line), "PHP", r.phpDocRoot()
	p.RuntimeReason = why
	if composer {
		p.Install = "composer check-platform-reqs --no-dev --lock && composer install --no-dev --optimize-autoloader --no-interaction"
	}
	// Inertia's SSR: built with the rest, run beside the web (laravel.go)
	ssr := cfg.Build.Command == "" && cfg.Static == "" && !pair && r.inertiaSSR()
	p.Install = join(p.Install, r.frontEnd(ssr))
	if cfg.Static == "" {
		p.Kind = Bundle
		if cfg.Build.Artifact == "" {
			p.Artifact, p.StaticFallback = BundleDir, false
		}
	}
	if p.Command != "" {
		return r.laravel(p, cfg, s, false, false)
	}
	// a bundle's executable is bin, at its top: frankenphp-bundle puts
	// FrankenPHP there as frankenphp
	root := ""
	if p.phpRoot != "public" {
		root = "--root " + p.phpRoot + " "
	}
	p.Command = "frankenphp-bundle " + root + ". " + p.Artifact + " && mv -T " + p.Artifact + "/frankenphp " + p.Artifact + "/bin"
	return r.laravel(p, cfg, s, true, ssr)
}

// phpVersion: the newest PHP line homeport runs (phpReleases, at the
// release it runs) that composer.json's require.php and every package
// composer.lock installs allow - the build installs --no-dev, so not the
// dev ones - and why, when that isn't the newest. Read as Composer reads a
// constraint - , or a space is and, | or || is or, ~8.4 is ^8.4 - with the
// version ranges npm's share (semver.go). One this can't read is left to the
// build's composer check-platform-reqs.
func (r reader) phpVersion() (line, why string, err error) {
	type asks struct{ who, php string }
	var all []asks
	if b, err := r.read("composer.json"); err == nil {
		var c struct {
			Require map[string]any `json:"require"`
		}
		if json.Unmarshal(b, &c) == nil {
			if php, _ := c.Require["php"].(string); strings.TrimSpace(php) != "" {
				all = append(all, asks{"composer.json", php})
			}
		}
	}
	if b, err := r.read("composer.lock"); err == nil {
		var l struct {
			Packages []struct {
				Name    string         `json:"name"`
				Require map[string]any `json:"require"`
			} `json:"packages"`
		}
		if json.Unmarshal(b, &l) == nil {
			for _, p := range l.Packages {
				if php, _ := p.Require["php"].(string); strings.TrimSpace(php) != "" {
					all = append(all, asks{"composer.lock's " + p.Name, php})
				}
			}
		}
	}
	type rule struct {
		asks
		rng versionRange
	}
	var rules []rule
	for _, a := range all {
		if rng, err := parseRange(composerRange(a.php)); err == nil {
			rules = append(rules, rule{a, rng})
		}
	}
	runs := "homeport runs PHP " + strings.Join(PHPVersions[:len(PHPVersions)-1], ", ") + " or " + PHPVersions[len(PHPVersions)-1]
	allows := func(rl rule, rel phpRelease) bool { return rl.rng.has(mustVersion(rel.Version)) }
	var newer *rule // what rules out the line above the one picked
	for i := len(phpReleases) - 1; i >= 0; i-- {
		rel, fits := phpReleases[i], true
		for _, rl := range rules {
			if !allows(rl, rel) {
				if fits && newer == nil {
					newer = &rl
				}
				fits = false
			}
		}
		if !fits {
			continue
		}
		if line = phpLine(rel.Version); i < len(phpReleases)-1 && newer != nil {
			why = fmt.Sprintf("PHP %s, as %s requires PHP %q", line, newer.who, newer.php)
		}
		return line, why, nil
	}
	for _, rl := range rules {
		if !slices.ContainsFunc(phpReleases, func(rel phpRelease) bool { return allows(rl, rel) }) {
			return "", "", fmt.Errorf("%s requires PHP %q: %s", rl.who, rl.php, runs)
		}
	}
	return "", "", fmt.Errorf("composer.json and composer.lock allow no one PHP: %s", runs)
}

// ~ with two parts: Composer's lets the minor rise (~8.4 is >=8.4 <9),
// npm's doesn't
var composerTilde = regexp.MustCompile(`~\s*(v?\d+\.\d+)(\s|,|\||$)`)

func composerRange(c string) string {
	c = composerTilde.ReplaceAllString(c, "^$1$2")
	c = strings.ReplaceAll(c, "||", "|")
	c = strings.ReplaceAll(c, "|", "||")
	return strings.ReplaceAll(c, ",", " ")
}
