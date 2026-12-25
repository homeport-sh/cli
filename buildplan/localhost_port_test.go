package buildplan_test

import (
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/homeport-sh/cli/buildplan"
)

// lanAddr is this machine's own IPv4 address, as a sandbox's is reached at.
func lanAddr(t *testing.T) string {
	t.Helper()
	as, _ := net.InterfaceAddrs()
	for _, a := range as {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && !n.IP.IsLoopback() {
			return n.IP.String()
		}
	}
	t.Skip("no address but localhost here")
	return ""
}

// freePort is a port nothing listens on.
func freePort(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, p, _ := net.SplitHostPort(l.Addr().String())
	return p
}

// A server on localhost at a port of its own (Fastify's getting started:
// listen({port: 3000})) is reached from outside at that port, where the
// host's port search finds it; not when the app has a server that's
// reachable already, however late it starts.
func TestTheBootOpensALocalhostServerAtItsOwnPort(t *testing.T) {
	ip := lanAddr(t)
	p := detect(t, js(`{"scripts":{"start":"node server.js"},"dependencies":{"express":"^5"}}`), buildplan.Settings{})
	i := strings.Index(p.Command, "printf '%s' '")
	boot := p.Command[i+len("printf '%s' '"):]
	boot = boot[:strings.Index(boot, "'")]
	// what listens in the sandbox, not on this machine
	if strings.Count(boot, `"/proc/net/"`) != 1 {
		t.Fatal("the boot reads no /proc/net")
	}
	boot = strings.Replace(boot, `"/proc/net/"`, `"./net-"`, 1)
	const head = "  sl  local_address rem_address   st tx_queue rx_queue\n"
	// 127.0.0.1:3000 and ::1:3000 listening, and a connection out
	const inside = head + "   0: 0100007F:0BB8 00000000:0000 0A 00000000:00000000\n   1: 0200A8C0:0BB8 0100A8C0:01BB 01 00000000:00000000\n"
	const inside6 = head + "   0: 00000000000000000000000001000000:0BB8 00000000000000000000000000000000:0000 0A 0:0\n" +
		"   1: 0000000000000000FFFF00000100007F:0BB9 00000000000000000000000000000000:0000 0A 0:0\n"
	const inner = `import http from "node:http"
const own = Number(process.env.OWN), pub = Number(process.env.PUB)
const s = http.createServer((q, r) => { let n = 0; q.on("data", c => n += c.length); q.on("end", () => r.end("own " + n)) })
`
	bins := map[string]string{}
	for _, rt := range []string{"node", "bun"} {
		if b, err := exec.LookPath(rt); err == nil {
			bins[rt] = b
		}
	}
	if b := os.Getenv("BUN_PINNED"); b != "" {
		bins["bun"] = b
	}
	for name, c := range map[string]struct {
		listen string
		open   bool
		tcp6   string // another process's
	}{
		"options":        {`s.listen({port: own, host: "localhost"})`, true, ""},
		"arguments":      {`s.listen(own, "127.0.0.1")`, true, ""},
		"both loopbacks": {`s.listen(own, "127.0.0.1"); http.createServer().listen(own, "::1").on("error", () => {})`, true, ""},
		"beside a public one": {`s.listen(own, "127.0.0.1")
http.createServer((q, r) => r.end("public")).listen(pub)`, false, ""},
		"before a late public one": {`s.listen(own, "127.0.0.1")
setTimeout(() => http.createServer((q, r) => r.end("public")).listen(pub), 2000)`, false, ""},
		"two of them": {`s.listen(own, "127.0.0.1"); http.createServer().listen(pub, "127.0.0.1")`, false, ""},
		"beside another process on every address": {`s.listen(own, "127.0.0.1")`, false,
			"   2: 00000000000000000000000000000000:1F90 00000000000000000000000000000000:0000 0A 0:0\n"},
	} {
		for rt, bin := range bins {
			t.Run(name+" "+rt, func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				_ = os.WriteFile(filepath.Join(dir, "boot.mjs"), []byte(boot), 0o644)
				_ = os.WriteFile(filepath.Join(dir, "server.mjs"), []byte(inner+c.listen+"\n"), 0o644)
				_ = os.WriteFile(filepath.Join(dir, "net-tcp"), []byte(inside), 0o644)
				_ = os.WriteFile(filepath.Join(dir, "net-tcp6"), []byte(inside6+c.tcp6), 0o644)
				own, pub := freePort(t), freePort(t)
				cmd := exec.Command(bin, map[string]string{"node": "--import", "bun": "--preload"}[rt], "./boot.mjs", "server.mjs")
				cmd.Dir, cmd.Env = dir, append(os.Environ(), "PORT="+freePort(t), "OWN="+own, "PUB="+pub)
				var out strings.Builder
				cmd.Stdout, cmd.Stderr = &out, &out
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
				post := func() string {
					hc := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
					r, err := hc.Post("http://"+ip+":"+own, "text/plain", strings.NewReader(strings.Repeat("x", 300000)))
					if err != nil {
						return err.Error()
					}
					defer r.Body.Close()
					b, _ := io.ReadAll(r.Body)
					return string(b)
				}
				if !c.open {
					time.Sleep(3500 * time.Millisecond)
					if got := post(); !strings.Contains(got, "refused") {
						t.Fatalf("an inner server opened: %s", got)
					}
					return
				}
				got := ""
				for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
					if got = post(); got == "own 300000" {
						return
					}
				}
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				t.Fatalf("not reached: %s\n%s", got, out.String())
			})
		}
	}
}
