package buildplan

import (
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/homeport-sh/cli/envfile"
)

// AppKey is a variable a service gives an app - Supabase's project URL and
// key, an AI API's key - that the app's code reads by name: for a person to
// fill in before the first build (a site's public one is built into it).
type AppKey struct {
	Name    string
	Service string // Supabase, Firebase, OpenAI, ...
	Where   string // where the service shows it, for a person
	// Public: the framework builds it into what the browser gets
	// (envfile.PublicPrefixes): not a secret, and the build needs it
	Public bool
}

// keyService is a service whose keys an app reads: the packages that use
// it, and the word its variables' names have.
type keyService struct {
	name, word, where string
	deps              []string
}

var keyServices = []keyService{
	{"Supabase", "SUPABASE", "Supabase dashboard: your project's Connect button, or Project Settings > API Keys",
		[]string{"@supabase/supabase-js", "@supabase/ssr", "@supabase/auth-helpers-nextjs", "@supabase/auth-helpers-react"}},
	{"Firebase", "FIREBASE", "Firebase console: Project settings > General > Your apps",
		[]string{"firebase", "firebase-admin"}},
	{"OpenAI", "OPENAI", "platform.openai.com: API keys", []string{"openai", "@ai-sdk/openai"}},
	{"Anthropic", "ANTHROPIC", "console.anthropic.com: API keys", []string{"@anthropic-ai/sdk", "@ai-sdk/anthropic"}},
	{"Gemini", "GEMINI", "aistudio.google.com: Get API key", []string{"@google/generative-ai", "@google/genai", "@ai-sdk/google"}},
	{"Gemini", "GOOGLE_GENERATIVE_AI", "aistudio.google.com: Get API key", nil},
	{"Groq", "GROQ", "console.groq.com: API keys", []string{"groq-sdk", "@ai-sdk/groq"}},
	{"Mistral", "MISTRAL", "console.mistral.ai: API keys", []string{"@mistralai/mistralai", "@ai-sdk/mistral"}},
	{"Stripe", "STRIPE", "Stripe dashboard: Developers > API keys", []string{"stripe", "@stripe/stripe-js", "@stripe/react-stripe-js"}},
	{"Clerk", "CLERK", "Clerk dashboard: Configure > API keys",
		[]string{"@clerk/nextjs", "@clerk/clerk-react", "@clerk/react-router", "@clerk/tanstack-react-start", "@clerk/astro"}},
	{"Resend", "RESEND", "resend.com: API Keys", []string{"resend"}},
	{"MongoDB", "MONGO", "MongoDB Atlas: your cluster's Connect button", []string{"mongodb", "mongoose"}},
}

// maxKeyFiles: the files read for an app's keys, at most.
const maxKeyFiles = 40

var (
	// what a JavaScript app's code reads by name
	keyReadRe = regexp.MustCompile(`(?:import\.meta\.env|process\.env)\.([A-Z][A-Z0-9_]*)|process\.env\[\s*['"]([A-Z][A-Z0-9_]*)['"]\s*\]`)
	// what a .env file sets
	keySetRe = regexp.MustCompile(`(?m)^\s*(?:export\s+)?([A-Z][A-Z0-9_]*)\s*=`)
	keySrcRe = regexp.MustCompile(`\.(ts|tsx|js|jsx|mjs|cjs|mts|cts|vue|svelte|astro)$`)
	// what isn't the app: dependencies, output, tests, one-off scripts,
	// and Supabase's own functions (they run on Supabase)
	keySkipRe = regexp.MustCompile(`(^|/)(node_modules|\.git|dist|build|out|\.next|\.output|\.svelte-kit|coverage|tests?|__tests__|_tests|e2e|scripts|supabase/functions)(/|$)|\.(test|spec)\.[a-z]+$`)
	// a file named for a service, or for the app's config
	keyNamedRe = regexp.MustCompile(`(?i)supabase|firebase|openai|anthropic|gemini|groq|mistral|stripe|clerk|resend|mongo|(^|/)(ai|llm|env|config)\.`)
	// where an app keeps its clients, and its framework's config
	keyDirsRe = regexp.MustCompile(`^(src/)?(lib|services|config|integrations|utils|api|hooks|app/api|server|store|context|contexts)/|^(vite|next|nuxt|astro|svelte)\.config\.`)
)

// keyExamples list the variables an app takes; keyEnvs set them for its
// build (Vite's and Next.js's own): a name one sets is the build's already.
var (
	keyExamples = []string{".env.example", ".env.sample", ".env.local.example", ".env.template", "env.example", ".env.production.example"}
	keyEnvs     = []string{".env", ".env.production", ".env.local", ".env.production.local"}
)

// keyRoot is the app's folder in fsys, as Postgres finds it.
func keyRoot(fsys fs.FS, s Settings) reader {
	r := reader{fsys: fsys, root: "."}
	if s.Root != "" {
		r.root = clean(s.Root)
	} else if a, _ := r.workspaceApp(); a != nil && !r.exists(ConfigFile) {
		r.root = a.dir
	}
	return r
}

// KeyFiles is what AppKeys reads, of paths (the repository's, by path): the
// app's .env examples and committed .env files, then its source files named
// for a service, then those where an app keeps its clients - at most
// maxKeyFiles, the shortest paths first. Nil when its package.json uses
// none of the services: there's nothing to read.
func KeyFiles(fsys fs.FS, s Settings, paths []string) []string {
	r := keyRoot(fsys, s)
	deps := r.deps()
	if !slices.ContainsFunc(keyServices, func(k keyService) bool { return slices.ContainsFunc(k.deps, func(d string) bool { return deps[d] }) }) {
		return nil
	}
	var envs, named, dirs []string
	for _, p := range paths {
		rel := p
		if r.root != "." {
			var ok bool
			if rel, ok = strings.CutPrefix(p, r.root+"/"); !ok {
				continue
			}
		}
		switch {
		case slices.Contains(keyExamples, rel) || slices.Contains(keyEnvs, rel):
			envs = append(envs, p)
		case !keySrcRe.MatchString(rel) || keySkipRe.MatchString(rel):
		case keyNamedRe.MatchString(rel):
			named = append(named, p)
		case keyDirsRe.MatchString(rel):
			dirs = append(dirs, p)
		}
	}
	byLen := func(a, b string) int {
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return strings.Compare(a, b)
	}
	slices.SortFunc(envs, byLen)
	slices.SortFunc(named, byLen)
	slices.SortFunc(dirs, byLen)
	out := slices.Concat(envs, named, dirs)
	return out[:min(len(out), maxKeyFiles)]
}

// AppKeys are the keys of a service the app in fsys reads (AppKey), sorted
// by service then name: from the files KeyFiles picks of those in fsys,
// less those a committed .env sets. Nil when it uses none.
func AppKeys(fsys fs.FS, s Settings) []AppKey {
	r := keyRoot(fsys, s)
	var paths []string
	_ = fs.WalkDir(fsys, r.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != r.root && (d.Name() == "node_modules" || d.Name() == ".git") {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			paths = append(paths, p)
		}
		return nil
	})
	read, set := map[string]bool{}, map[string]bool{}
	for _, p := range KeyFiles(fsys, s, paths) {
		b, err := (reader{fsys: fsys, root: "."}).read(p)
		if err != nil {
			continue
		}
		switch base := path.Base(p); {
		case slices.Contains(keyEnvs, base):
			for _, m := range keySetRe.FindAllSubmatch(b, -1) {
				set[string(m[1])] = true
			}
		case slices.Contains(keyExamples, base):
			for _, m := range keySetRe.FindAllSubmatch(b, -1) {
				read[string(m[1])] = true
			}
		default:
			for _, m := range keyReadRe.FindAllSubmatch(b, -1) {
				read[string(m[1])+string(m[2])] = true
			}
		}
	}
	var out []AppKey
	for name := range read {
		if set[name] || !envfile.ValidName(name) {
			continue
		}
		for _, k := range keyServices {
			if strings.Contains(name, k.word) {
				out = append(out, AppKey{Name: name, Service: k.name, Where: k.where, Public: envfile.DefaultAvailable(name) == envfile.Build})
				break
			}
		}
	}
	slices.SortFunc(out, func(a, b AppKey) int { return strings.Compare(a.Service+"\x00"+a.Name, b.Service+"\x00"+b.Name) })
	return out
}
