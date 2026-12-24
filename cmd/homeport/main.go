// Command homeport is the CLI of homeport, the hosted platform at
// homeport.sh: sign in from a terminal (`homeport login`), link a folder to
// an app (`homeport link`), and deploy it (`homeport deploy`) - the working
// tree, built and released as a pushed commit would be. `homeport
// build-plan` is what every hosted build runs on a checkout, and anyone can
// run it to see what a build will do.
package main

import (
	"fmt"
	"os"
)

// version is the release version, stamped from the git tag at build time via
// -ldflags "-X main.version=…" (GoReleaser). Plain `go build` reports "dev".
var version = "dev"

func main() {
	os.Exit(newApp().run(os.Args[1:]))
}

func (a *app) usage() {
	fmt.Fprint(a.out, `homeport — the CLI of homeport.sh

  homeport login      sign in: approve this device on the dashboard
                      [--name <device>] [--no-browser]
  homeport whoami     who you're signed in as, and your teams
  homeport logout     sign out: this device's session is revoked
  homeport link       link this folder to an app's environment; an --app
                      the team hasn't is created, asked first
                      [--team <slug>] [--app <name>] [--env <name>] [--yes]
                      [--private]
  homeport deploy     upload this folder's working tree (what git would
                      commit, uncommitted changes included) and have
                      homeport build and release it; follows it until
                      it's live, then prints its address. In a folder
                      nothing links, its app (named after the folder, or
                      --app) is created, asked first, and linked
                      [--run <cmd>] [--release <cmd>… | --no-release]
                      [--process name=cmd]…
                      [--save] [--unset run|release|processes|octane]…
                      [--team <slug> --app <name> [--env <name>]]
                      [--yes] [--private] [--detach] [--timeout 30m]
  homeport rollback   lists the earlier releases you can roll back to;
                      rollback <deploy|commit> ships that build again, no
                      build, as the dashboard's Roll back to this; asks
                      first [--yes] [--run-release] [--env <name>]
                      [--detach] [--timeout 30m]
  homeport logs       an environment's runtime logs (what the app printed):
                      its newest lines; --follow (-f) keeps reading
                      what's new until Ctrl-C
                      [--process <name>] [--errors]
                      [--env <name>] [--team <slug> --app <name>]
  homeport audit      who changed what, and when, newest first: the linked
                      environment's (--all-envs: every environment of
                      the app); --app an app's, every environment of it
                      (--env: one); --team alone (or in a folder nothing
                      links) the whole team's. For the team's owner, or
                      a team token that may audit:read
                      [--actor <email>|<token name>|support|homeport]
                      [--kind <kind>] [--since 7d] [--until 2026-11-15]
                      [--limit 50] [--json [--cursor <next>]]
                      [--export csv|json [--output <file>|-]]
                      [--env <name>] [--team <slug> [--app <name>]]
  homeport env set    sets an environment's variables: NAME=value…, or a
                      file variable (a certificate, a key, any multi-line
                      or binary value) the app reads at /run/secrets/NAME:
                      [NAME] --from-file <path>
                      [--env <name>] [--team <slug> --app <name>]
  homeport env unset  removes variables: NAME…
  homeport env ls     an environment's variables by name; never a value
  homeport env get    a variable's value: NAME [--resolved]; never a secret's
  homeport env pull   an environment's database and storage credentials into
                      .env.local (0600), to develop against; never
                      production's, never your app's own variables
                      [--env <name>]
  homeport domains ls an app's platform domains (its tenants' own, which
                      the app adds through the Domains API): each one's
                      status, and why it isn't live
  homeport domains add <domain> [--no-www]
                      adds one, and says the DNS records to set; a root's
                      www. (a www.'s root) with it, redirecting to it, not
                      billed, unless --no-www
  homeport domains get <domain>
                      one's status and DNS records
  homeport domains remove <domain>
                      removes one: it stops being served; asks first [--yes]
  homeport domains connect <domain>
                      opens its DNS provider to set its records in one sign-in [--no-browser]
  homeport domains proxy <domain> on|off
                      puts one of its own live domains behind its DNS provider's proxy, or out [--no-browser]
                      each [--env <name>] [--team <slug> --app <name>]
  homeport queue status
                      how an environment's background jobs run, what the
                      last drain said is waiting, and its recent drains
  homeport queue drain
                      runs the app's drain here, with its .env, until the
                      queue is empty; --remote starts one on homeport
  homeport queue retry-failed
                      runs its retry here; --remote on homeport
                      each [--env <name>] [--team <slug> --app <name>]
  homeport run -- <args to ./bin>
                      runs a command once on homeport, in the live
                      release with its variables and database (a fix,
                      a migration, artisan or a script); prints what it
                      says as it runs, and exits as it did. One at a
                      time; never interactive. For the team's owner, or
                      a team token that may commands:run
                      [--timeout 10m] [--env <name>]
                      [--team <slug> --app <name>]
  homeport token create --name <where>
                      a team API token for CI (HOMEPORT_TOKEN), printed
                      once: for one environment, every app permission there
                      [--team <slug>] [--app <name>] [--env <name>]
  homeport mcp        an MCP server on stdio, for your editor or agent:
                      claude mcp add homeport -- homeport mcp
                      every change is asked of you through the editor
                      [--allow-changes] makes changes with nobody asked -
                      production included; only for an editor that can't ask
  homeport dev        serves this folder's api/ handlers on :3000, as a
                      deploy builds them, reloading as they change; prints
                      the line that sends the frontend's /api to it
                      [--port 3000]
  homeport build-plan [--settings file.json] [dir]
                      what a hosted build runs for this repository (JSON):
                      detected without a homeport.yaml, or from one
  homeport version    this CLI's version

--release again is another release command, run after the one before it.
--run, --release and --process change this deploy alone, as the dashboard's
"Redeploy with changes" does; --save keeps them for every deploy after it.
--yes creates an app the team hasn't without asking: needed in CI, where
there's no terminal to ask in. --private makes that app private: only the
team's own apps reach it, never the internet.

In CI, set HOMEPORT_TOKEN to a token from homeport token create. Exit codes:
0 live, 1 error, 2 usage, 3 not signed in, 4 build failed, 5 release
failed, 6 timed out.
`)
}
