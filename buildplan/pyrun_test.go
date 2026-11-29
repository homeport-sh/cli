package buildplan_test

import (
	"strings"
	"testing"

	"github.com/homeport-sh/cli/buildplan"
)

// A Python app's start command is what a person would type: `flask run`,
// `gunicorn app:app`, `python app.py`. A leading python is the bundle's own
// interpreter (its bin), so it goes; a first word that is neither an option,
// a .py file nor a path is a script the app's dependencies install, run by
// that interpreter from the bundle. Args to python (`-m flask`, `app.py`)
// stay as they are.
func TestAPythonStartCommandAsTyped(t *testing.T) {
	flask := pyproject([]string{"flask>=3.1", "gunicorn>=23"}, "app.py", "from flask import Flask\n\napp = Flask(__name__)\n")
	for _, c := range []struct{ run, want string }{
		{"flask --app app run --host=0.0.0.0 --port=$PORT", ".homeport/scripts/flask --app app run --host=0.0.0.0 --port=$PORT"},
		{"gunicorn --bind 0.0.0.0:$PORT app:app", ".homeport/scripts/gunicorn --bind 0.0.0.0:$PORT app:app"},
		{"python app.py", "app.py"},
		{"python3 -m flask run --port $PORT", "-m flask run --port $PORT"},
		{"python3.12 app.py", "app.py"},
		{"-m flask run --port $PORT", "-m flask run --port $PORT"},
		{"app.py --port $PORT", "app.py --port $PORT"},
		{"src/serve.py", "src/serve.py"},
	} {
		p := detect(t, flask, buildplan.Settings{Run: c.run})
		if p.Run != c.want {
			t.Errorf("%q: run %q, want %q", c.run, p.Run, c.want)
		}
		if err := buildplan.CheckRun(p.Run); err != nil {
			t.Errorf("%q: %v", c.run, err)
		}
	}
}

// The script is copied into the bundle from what the install put in the
// build's Python, after the bundle is made; one no dependency installs
// fails the build, saying so, instead of the app failing to start.
func TestAPythonScriptGoesInTheBundle(t *testing.T) {
	p := detect(t, pyproject([]string{"flask>=3.1"}, "app.py", "from flask import Flask\n\napp = Flask(__name__)\n"),
		buildplan.Settings{Run: "flask --app app run --port=$PORT"})
	copyAt := strings.Index(p.Command, "cp .homeport-build/python/bin/flask .homeport-bundle/.homeport/scripts/flask")
	if copyAt < 0 {
		t.Fatalf("the script isn't copied: %s", p.Command)
	}
	if strings.LastIndex(p.Command, "rm -rf .homeport-bundle") > copyAt {
		t.Errorf("copied before the bundle is made")
	}
	if !strings.Contains(p.Command, "a command of the app runs flask, but none of its dependencies installs it") {
		t.Errorf("no message for a missing script: %s", p.Command)
	}
}

// Processes, release commands and crons are commands too.
func TestPythonScriptsInEveryCommand(t *testing.T) {
	p := detect(t, pyproject([]string{"flask>=3.1", "celery>=5", "flask-migrate>=4"}, "app.py", "from flask import Flask\n\napp = Flask(__name__)\n"),
		buildplan.Settings{Release: []string{"flask db upgrade"}, Processes: []buildplan.Process{{Name: "worker", Run: "celery -A app worker"}}})
	if len(p.Release) != 1 || p.Release[0] != ".homeport/scripts/flask db upgrade" {
		t.Errorf("release: %q", p.Release)
	}
	if len(p.Processes) != 1 || p.Processes[0].Run != ".homeport/scripts/celery -A app worker" {
		t.Errorf("processes: %+v", p.Processes)
	}
	for _, s := range []string{"flask", "celery"} {
		if !strings.Contains(p.Command, "cp .homeport-build/python/bin/"+s+" .homeport-bundle/.homeport/scripts/"+s) {
			t.Errorf("%s isn't copied", s)
		}
	}
}

// A start command that listens on a port of its own, not $PORT, is never
// reached: the plan says so.
func TestAPythonStartCommandOnItsOwnPort(t *testing.T) {
	p := detect(t, pyproject([]string{"flask>=3.1"}, "app.py", "from flask import Flask\n\napp = Flask(__name__)\n"),
		buildplan.Settings{Run: "flask --app app run --host=0.0.0.0 --port=8080"})
	found := false
	for _, w := range p.Warnings {
		found = found || strings.Contains(w, "8080") && strings.Contains(w, "$PORT")
	}
	if !found {
		t.Errorf("no warning: %q", p.Warnings)
	}
}
