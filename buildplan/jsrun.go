package buildplan

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// jsRunners are the first words of a JavaScript command typed as in a
// terminal, none of which is an argument to a bundle's bin.
var jsRunners = []string{"bun", "node", "npm", "pnpm", "yarn", "bunx", "npx"}

// typedCommand reads a command a person typed (bun server.ts, npm run
// serve) as parseStart reads a script; typed is false for args to bin, which
// stay as they are.
func typedCommand(scripts map[string]string, cmd string) (st start, typed bool, err error) {
	f := strings.Fields(cmd)
	if len(f) == 0 || !slices.Contains(jsRunners, f[0]) {
		return start{}, false, nil
	}
	const name = " typed" // no script's name
	all := maps.Clone(scripts)
	if all == nil {
		all = map[string]string{}
	}
	all[name] = cmd
	st, err = parseStart(all, name, 0)
	return st, true, err
}

// jsAsTyped makes each of a Bun or Node bundle's commands - its start
// command, release commands, processes, crons and queue drain - args to its
// bin, which is Bun or Node itself, as a person would type them. detected is
// how the app's own start script runs, which a start command naming that
// script is. One that can't run in the sandbox fails the build, not the
// app's start.
func (r reader) jsAsTyped(p *Plan, detected string) error {
	scripts := r.pkg().Scripts
	fix := func(what, cmd string, web bool) (string, error) {
		st, typed, err := typedCommand(scripts, cmd)
		if !typed {
			return cmd, nil
		}
		f := strings.Fields(cmd)
		if web && detected != "" && slices.Contains([]string{"start", "run start"}, strings.Join(f[1:], " ")) {
			return detected, nil
		}
		st.unwrapExec()
		says := fmt.Sprintf("the %s (%s)", what, cmd)
		switch {
		case err == nil && st.file != "":
			flags := st.flags
			if st.runtime != p.Runtime {
				flags = nil // the other runtime's
			}
			if web && !slices.Contains(flags, "./"+bootFile) {
				return runArgs(p.Runtime, st.file, flags, st.args), nil
			}
			return strings.Join(slices.Concat(flags, []string{st.file}, st.args), " "), nil
		case err == nil && migrateBins[st.bin] != "" && r.prodDeps()[st.bin]:
			return strings.Join(slices.Concat([]string{migrateBinFile(st.bin)}, st.args), " "), nil
		case err == nil:
			return "", fmt.Errorf("%s runs %s, a dependency's command: set it to that command's file under node_modules, or to a file of the app's", says, st.bin)
		case errors.Is(err, errShell) && st.says == cmd && len(f) > 1 && (f[0] == "bun" || f[0] == "node"):
			return strings.Join(f[1:], " "), nil // flags alone: bin's as they are
		case errors.Is(err, errEnv):
			return "", fmt.Errorf("%s runs a script that sets %s: set that as an environment variable of the app instead", says, strings.Join(st.vars, ", "))
		}
		return "", fmt.Errorf("%s can't run without a shell or a package manager, which the sandbox doesn't have: set it to the file it runs, like `%s server.js`", says, p.Runtime)
	}
	var errs []error
	set := func(what string, cmd *string, web bool) {
		v, err := fix(what, *cmd, web)
		if err != nil {
			errs = append(errs, err)
			return
		}
		*cmd = v
	}
	set("start command", &p.Run, true)
	for i := range p.Release {
		set("release command", &p.Release[i], false)
	}
	for i := range p.Processes {
		set(fmt.Sprintf("process %q", p.Processes[i].Name), &p.Processes[i].Run, false)
	}
	for i := range p.Crons {
		set(fmt.Sprintf("cron %q", p.Crons[i].Name), &p.Crons[i].Command, false)
	}
	if p.Queue != nil {
		set("queue drain", &p.Queue.Drain, false)
	}
	return errors.Join(errs...)
}
