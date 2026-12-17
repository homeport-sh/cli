package buildplan

import (
	"slices"
	"strings"
	"testing"
)

func TestFileProtect(t *testing.T) {
	got, err := FileProtect([]byte("protect:\n  - /admin\n  - /internal/docs\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []string{"/admin", "/internal/docs"}) {
		t.Fatalf("got %q", got)
	}
}

func TestFileProtectNone(t *testing.T) {
	got, err := FileProtect([]byte("health: /up\n"))
	if err != nil || got != nil {
		t.Fatalf("got %q, %v", got, err)
	}
}

// "/" is the whole app: a staging site only the team opens
func TestFileProtectWholeApp(t *testing.T) {
	got, err := FileProtect([]byte("protect: [/]\n"))
	if err != nil || !slices.Equal(got, []string{"/"}) {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestFileProtectRefuses(t *testing.T) {
	for _, c := range []struct{ yaml, want string }{
		{"protect: [admin]", "starts with /"},
		{"protect: [/admin/]", "trailing /"},
		{"protect: [/a/../b]", ". or .."},
		{"protect: [/a b]", "letters, digits"},
		{"protect: [/__homeport/x]", "the host's"},
		{"protect: [/.well-known]", "the host's"},
		{"protect: [/admin, /admin]", "named twice"},
		{"protect: [/" + strings.Repeat("a", 200) + "]", "at most"},
		{"protect: [" + strings.Repeat("/a,", 20) + "/b]", "at most 20"},
	} {
		_, err := FileProtect([]byte(c.yaml))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", c.yaml, err, c.want)
		}
		if err != nil && !strings.Contains(err.Error(), "protect") {
			t.Errorf("%s: %v doesn't say protect", c.yaml, err)
		}
	}
}
