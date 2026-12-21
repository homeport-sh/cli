package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/homeport-sh/cli/internal/cloud"
)

const runUsage = `usage: homeport run [--timeout 10m] [--env <environment>] [--team <slug> --app <name>] -- <args to ./bin>`

// runEvery is how often a run's output is read: homeport keeps it a
// second at a time.
var runEvery = time.Second

// runCommand is `homeport run`: a command - args to the app's ./bin, as a release
// or cron command - run once on homeport in the environment's live
// release, with its variables and database; what it prints follows here,
// and it exits as the command did. Never interactive; one at a time.
func (a *app) runCommand(ctx context.Context, args []string) error {
	fs, f := a.envFlagSet("run")
	timeout := fs.Duration("timeout", 0, "the longest it runs, 10s to 1h (default 10m)")
	if err := fs.Parse(args); err != nil { // the command's args follow the flags
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return withCode(exitUsage, err)
	}
	command := strings.Join(fs.Args(), " ")
	if command == "" {
		return usageErr("%s", runUsage)
	}
	if *timeout != 0 && (*timeout < 10*time.Second || *timeout > time.Hour || *timeout%time.Second != 0) {
		return usageErr("--timeout is whole seconds, 10s to 1h")
	}
	c, t, _, err := a.envTarget(ctx, f)
	if err != nil {
		return err
	}
	run, err := c.RunCommand(ctx, t.link.Team, t.link.App, command, int(*timeout/time.Second))
	if err != nil {
		return err
	}
	fmt.Fprintf(a.err, "Running %s in %s (%s)\n", command, envWhere(t), run.ID)
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	var after int64
	for {
		r, err := c.CommandRunAfter(ctx, t.link.Team, t.link.App, run.ID, after)
		if err != nil {
			if ctx.Err() != nil {
				return a.runLeft()
			}
			return err
		}
		if r.Skipped {
			fmt.Fprintln(a.err, "[… more came than a run keeps: the start of this is gone]")
		}
		fmt.Fprint(a.out, r.Output)
		after = r.Next
		if r.Status != "running" {
			return runEnd(r)
		}
		if err := a.sleep(ctx, runEvery); err != nil {
			return a.runLeft()
		}
	}
}

// runLeft: Ctrl-C stops following, not the run.
func (a *app) runLeft() error {
	return errors.New("stopped following: the command goes on on homeport, its output on the app's dashboard")
}

// runEnd is how the run ended, as an exit: the command's own code.
func runEnd(r *cloud.CommandRun) error {
	took := ""
	if r.DurationMS != nil {
		took = " after " + (time.Duration(*r.DurationMS) * time.Millisecond).Round(time.Second).String()
	}
	switch {
	case r.Status == "succeeded":
		return nil
	case r.Status == "timed_out":
		return withCode(exitTimeout, fmt.Errorf("stopped at its timeout (%ds)", r.TimeoutSeconds))
	case r.ExitCode != nil && *r.ExitCode != 0:
		return withCode(*r.ExitCode, fmt.Errorf("it exited %d%s", *r.ExitCode, took))
	case r.Reason != "":
		return errors.New(r.Reason)
	}
	return fmt.Errorf("it %s", strings.ReplaceAll(r.Status, "_", " "))
}
