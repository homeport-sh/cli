package buildplan

import (
	"io/fs"
	"regexp"
	"slices"
	"strings"
)

// Postgres says why the app in s.Root of fsys uses a Postgres database, as
// its own files say: a driver among its dependencies, or a framework that
// keeps its data there (Laravel: sessions, cache and queue default to the
// database; Django). "" when nothing says so. A new app is offered a
// database by it, before a first deploy fails for want of one.
func Postgres(fsys fs.FS, s Settings) string {
	r := reader{fsys: fsys, root: "."}
	if s.Root != "" {
		r.root = clean(s.Root)
	} else if a, _ := r.workspaceApp(); a != nil && !r.exists(ConfigFile) {
		r.root = a.dir
	}
	if r.requires("laravel/framework") {
		return "Laravel keeps its sessions, cache and queue in the database"
	}
	deps := r.deps()
	if d := slices.IndexFunc(jsPostgres, func(n string) bool { return deps[n] }); d >= 0 {
		return "it depends on " + jsPostgres[d]
	}
	py := r.pyDeps()
	if d := slices.IndexFunc(pyPostgres, func(n string) bool { return py[n] }); d >= 0 {
		return "it depends on " + pyPostgres[d]
	}
	if b, err := r.read("go.mod"); err == nil {
		if m := goPostgres.FindSubmatch(b); m != nil {
			return "it depends on " + string(m[1])
		}
	}
	if b, err := r.read("Cargo.toml"); err == nil {
		for line := range strings.SplitSeq(string(b), "\n") {
			m := rustCrate.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			if m[1] == "postgres" || m[1] == "tokio-postgres" || strings.Contains(line, `"postgres"`) {
				return "it depends on " + m[1]
			}
		}
	}
	return ""
}

var (
	// jsPostgres: JavaScript's Postgres drivers and the clients that bring
	// their own (Prisma's engine)
	jsPostgres = []string{"pg", "postgres", "@neondatabase/serverless", "@vercel/postgres", "pg-promise", "slonik", "@prisma/client", "prisma"}
	// pyPostgres: Python's drivers, by normalised name, and Django (its
	// models, sessions and admin live in a database)
	pyPostgres = []string{"psycopg", "psycopg-binary", "psycopg2", "psycopg2-binary", "asyncpg", "django"}
	goPostgres = regexp.MustCompile(`(?m)^\s*(?:require\s+)?(github\.com/jackc/pgx(?:/v\d+)?|github\.com/lib/pq)\s+v`)
	// a crate that is Postgres's own, or sqlx or diesel (with its postgres
	// feature on the line)
	rustCrate = regexp.MustCompile(`^\s*(tokio-postgres|postgres|diesel|sqlx)\s*=`)
)
