package buildplan_test

import (
	"testing"

	"github.com/homeport-sh/cli/buildplan"
)

// An app whose own dependencies talk to Postgres (or Laravel, whose
// sessions, cache and queue default to the database) says so before its
// first deploy, and why: a new app gets a database with it, not a failed
// first deploy.
func TestWhatSaysAnAppUsesPostgres(t *testing.T) {
	for name, c := range map[string]struct {
		files map[string]string
		s     buildplan.Settings
		want  bool
	}{
		"node-postgres":       {js(`{"dependencies":{"express":"5","pg":"8"}}`), buildplan.Settings{}, true},
		"postgres.js":         {js(`{"dependencies":{"postgres":"3"}}`), buildplan.Settings{}, true},
		"Neon's driver":       {js(`{"dependencies":{"@neondatabase/serverless":"1","drizzle-orm":"0.44"}}`), buildplan.Settings{}, true},
		"Prisma":              {js(`{"dependencies":{"@prisma/client":"6"},"devDependencies":{"prisma":"6"}}`), buildplan.Settings{}, true},
		"a dev dependency":    {js(`{"devDependencies":{"pg":"8"}}`), buildplan.Settings{}, true},
		"no database":         {js(`{"dependencies":{"hono":"4"}}`), buildplan.Settings{}, false},
		"a name like it":      {js(`{"dependencies":{"pg-connection-string":"2","postgres-array":"3"}}`), buildplan.Settings{}, false},
		"in a folder":         {map[string]string{"api/package.json": `{"dependencies":{"pg":"8"}}`, "api/package-lock.json": "{}"}, buildplan.Settings{Root: "api"}, true},
		"Laravel":             {laravel(nil), buildplan.Settings{}, true},
		"Symfony":             {map[string]string{"composer.json": `{"require":{"symfony/framework-bundle":"^7.0"}}`, "composer.lock": "{}"}, buildplan.Settings{}, false},
		"psycopg":             {map[string]string{"requirements.txt": "fastapi==0.115\npsycopg[binary]==3.2\n"}, buildplan.Settings{}, true},
		"asyncpg, pyproject":  {map[string]string{"pyproject.toml": "[project]\nname = \"x\"\ndependencies = [\"asyncpg>=0.30\"]\n"}, buildplan.Settings{}, true},
		"Django":              {map[string]string{"requirements.txt": "Django==5.2\n", "manage.py": ""}, buildplan.Settings{}, true},
		"Flask alone":         {map[string]string{"requirements.txt": "flask==3.1\n"}, buildplan.Settings{}, false},
		"pgx":                 {map[string]string{"go.mod": "module x\n\ngo 1.27\n\nrequire github.com/jackc/pgx/v5 v5.7.0\n"}, buildplan.Settings{}, true},
		"lib/pq":              {map[string]string{"go.mod": "module x\n\ngo 1.27\n\nrequire (\n\tgithub.com/lib/pq v1.10.9\n)\n"}, buildplan.Settings{}, true},
		"a Go app without":    {map[string]string{"go.mod": "module x\n\ngo 1.27\n"}, buildplan.Settings{}, false},
		"sqlx on postgres":    {map[string]string{"Cargo.toml": "[dependencies]\nsqlx = { version = \"0.8\", features = [\"postgres\", \"runtime-tokio\"] }\n"}, buildplan.Settings{}, true},
		"tokio-postgres":      {map[string]string{"Cargo.toml": "[dependencies]\ntokio-postgres = \"0.7\"\n"}, buildplan.Settings{}, true},
		"sqlx on sqlite only": {map[string]string{"Cargo.toml": "[dependencies]\nsqlx = { version = \"0.8\", features = [\"sqlite\"] }\n"}, buildplan.Settings{}, false},
	} {
		why := buildplan.Postgres(repo(c.files), c.s)
		if (why != "") != c.want {
			t.Errorf("%s: %q, want uses Postgres %v", name, why, c.want)
		}
	}
}
