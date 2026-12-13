package buildplan_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/homeport-sh/cli/buildplan"
)

// The keys a service gives an app (Supabase's, Firebase's, an AI API's) are
// what its code reads by name - read from its files, as named there (a
// Lovable app's VITE_SUPABASE_PUBLISHABLE_KEY, not a guess), for a person
// to fill in before the first build. A name the committed .env sets is the
// build's already; a script's or a test's isn't the app's.
func TestAnAppsKeysAreWhatItsCodeReads(t *testing.T) {
	lovable := map[string]string{
		"package.json":                        `{"scripts":{"build":"vite build"},"dependencies":{"@supabase/supabase-js":"^2","openai":"^4"},"devDependencies":{"vite":"^5"}}`,
		"package-lock.json":                   "{}",
		"src/integrations/supabase/client.ts": "const url = import.meta.env.VITE_SUPABASE_URL\nconst key = import.meta.env.VITE_SUPABASE_PUBLISHABLE_KEY\n",
		"src/lib/ai.ts":                       "new OpenAI({ apiKey: process.env.OPENAI_API_KEY, model: process.env['OPENAI_MODEL'] })\n",
		"src/firebase/config.ts":              "apiKey: import.meta.env.VITE_FIREBASE_API_KEY,\n",
		".env.example":                        "VITE_SUPABASE_URL=\nVITE_GEMINI_API_KEY=\nPORT=3000\n",
		".env":                                "VITE_FIREBASE_API_KEY=abc\n",
		"scripts/seed.ts":                     "process.env.SUPABASE_SERVICE_ROLE_KEY\n",
		"src/__tests__/client.test.ts":        "process.env.STRIPE_SECRET_KEY\n",
		"node_modules/x/index.js":             "process.env.ANTHROPIC_API_KEY\n",
		"src/components/Chat.tsx":             "import.meta.env.VITE_GROQ_API_KEY\n",
		"src/pages/Unrelated.tsx":             "import.meta.env.VITE_MISTRAL_KEY\n",
	}
	var paths []string
	for p := range lovable {
		paths = append(paths, p)
	}
	files := buildplan.KeyFiles(repo(lovable), buildplan.Settings{}, paths)
	for _, p := range []string{"src/integrations/supabase/client.ts", "src/lib/ai.ts", "src/firebase/config.ts", ".env.example", ".env"} {
		if !slices.Contains(files, p) {
			t.Errorf("KeyFiles has no %s: %q", p, files)
		}
	}
	for _, p := range []string{"scripts/seed.ts", "src/__tests__/client.test.ts", "node_modules/x/index.js", "package.json"} {
		if slices.Contains(files, p) {
			t.Errorf("KeyFiles reads %s", p)
		}
	}
	keys := buildplan.AppKeys(repo(lovable), buildplan.Settings{})
	got := map[string]buildplan.AppKey{}
	for _, k := range keys {
		got[k.Name] = k
	}
	for name, service := range map[string]string{"VITE_SUPABASE_URL": "Supabase", "VITE_SUPABASE_PUBLISHABLE_KEY": "Supabase",
		"OPENAI_API_KEY": "OpenAI", "OPENAI_MODEL": "OpenAI", "VITE_GEMINI_API_KEY": "Gemini"} {
		if got[name].Service != service || got[name].Where == "" {
			t.Errorf("%s: %+v", name, got[name])
		}
	}
	if !got["VITE_SUPABASE_URL"].Public || got["OPENAI_API_KEY"].Public {
		t.Errorf("public: %+v %+v", got["VITE_SUPABASE_URL"], got["OPENAI_API_KEY"])
	}
	for _, name := range []string{"VITE_FIREBASE_API_KEY", "SUPABASE_SERVICE_ROLE_KEY", "STRIPE_SECRET_KEY", "ANTHROPIC_API_KEY", "PORT"} {
		if _, ok := got[name]; ok {
			t.Errorf("%s is no key to ask for", name)
		}
	}
	// grouped by service, then by name
	if !slices.IsSortedFunc(keys, func(a, b buildplan.AppKey) int {
		return strings.Compare(a.Service+"\x00"+a.Name, b.Service+"\x00"+b.Name)
	}) {
		t.Errorf("unsorted: %+v", keys)
	}
	// an app that uses none of the services reads nothing more
	plain := map[string]string{"package.json": `{"scripts":{"build":"vite build"},"devDependencies":{"vite":"^5"}}`, "package-lock.json": "{}",
		"src/lib/x.ts": "import.meta.env.VITE_SUPABASE_URL\n"}
	if f := buildplan.KeyFiles(repo(plain), buildplan.Settings{}, []string{"package.json", "src/lib/x.ts"}); f != nil {
		t.Errorf("no services: %q", f)
	}
	// at most 40 files, the named ones first
	many := map[string]string{"package.json": `{"dependencies":{"@supabase/supabase-js":"^2"}}`, "package-lock.json": "{}"}
	var all []string
	for i := range 60 {
		p := "src/lib/m" + strings.Repeat("x", i) + ".ts"
		many[p], all = "", append(all, p)
	}
	all = append(all, "src/lib/deeper/supabase.ts")
	f := buildplan.KeyFiles(repo(many), buildplan.Settings{}, all)
	if len(f) != 40 || f[0] != "src/lib/deeper/supabase.ts" {
		t.Errorf("cap: %d %q", len(f), f[:1])
	}
	// in a folder: its own files, by their paths in the repository
	sub := map[string]string{"web/package.json": `{"dependencies":{"firebase":"^11"}}`, "web/package-lock.json": "{}",
		"web/src/firebase.ts": "import.meta.env.VITE_FIREBASE_PROJECT_ID\n", "api/src/lib/x.ts": "process.env.FIREBASE_ADMIN_KEY\n"}
	f = buildplan.KeyFiles(repo(sub), buildplan.Settings{Root: "web"}, []string{"web/package.json", "web/src/firebase.ts", "api/src/lib/x.ts"})
	if !slices.Equal(f, []string{"web/src/firebase.ts"}) {
		t.Errorf("folder: %q", f)
	}
	if k := buildplan.AppKeys(repo(sub), buildplan.Settings{Root: "web"}); len(k) != 1 || k[0].Name != "VITE_FIREBASE_PROJECT_ID" {
		t.Errorf("folder keys: %+v", k)
	}
}
