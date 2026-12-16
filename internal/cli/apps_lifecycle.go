// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/ui"
)

const defaultLifecycleTimeout = 5 * time.Minute

// maxConsecutiveNotFound ends --wait when the app keeps answering 404. A
// single 404 can happen on a dashboard workspace switch; five in a row at the
// 3 s interval is ~30 s, long enough to ride that out.
const maxConsecutiveNotFound = 5

// pollConfig drives --wait; tests inject a fake clock so they don't sleep.
type pollConfig struct {
	interval time.Duration
	now      func() time.Time
	sleep    func(ctx context.Context, d time.Duration) error
}

func defaultPollConfig() pollConfig {
	return pollConfig{
		interval: 3 * time.Second,
		now:      time.Now,
		sleep: func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		},
	}
}

func newAppsStopCmd() *cobra.Command    { return newAppsLifecycleCmd("stop") }
func newAppsStartCmd() *cobra.Command   { return newAppsLifecycleCmd("start") }
func newAppsRestartCmd() *cobra.Command { return newAppsLifecycleCmd("restart") }

func newAppsLifecycleCmd(action string) *cobra.Command {
	return newAppsLifecycleCmdWith(action, func(t string) *api.Client { return api.NewClient(t) }, localgit.New(), defaultPollConfig())
}

type lifecycleOptions struct {
	sel     appSelector
	wait    bool
	timeout time.Duration
}

func newAppsLifecycleCmdWith(action string, newClient clientFactory, git localgit.Git, poll pollConfig) *cobra.Command {
	opts := lifecycleOptions{sel: appSelector{remote: defaultRemote, verifyRemoteCompute: true}}
	title := strings.ToUpper(action[:1]) + action[1:]

	cmd := &cobra.Command{
		Use:   action + " [NAME|UUID]",
		Short: title + " an app",
		Long: title + " a Lyngbak app.\n\n" +
			"The change runs in the background: the command returns once Lyngbak accepts it.\n" +
			"Pass --wait to follow the app until it is " + lifecycleTargetWord(action) + " (or --timeout passes).\n\n" +
			"With no NAME, the app comes from $LYNGBAK_APP, then the `lyngbak` git remote of a\n" +
			"linked repo, then an interactive picker (terminal only).\n\n" +
			"The API token needs the apps:deploy permission.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				opts.sel.app = args[0]
			}
			return runAppsLifecycle(cmd.Context(), action, newClient, git, poll, opts, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	cmd.Flags().StringVarP(&opts.sel.project, "project", "p", "", "Disambiguate by project name or UUID")
	cmd.Flags().StringVarP(&opts.sel.workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	cmd.Flags().BoolVar(&opts.wait, "wait", false, "Wait until the app is "+lifecycleTargetWord(action))
	cmd.Flags().DurationVar(&opts.timeout, "timeout", defaultLifecycleTimeout, "How long --wait waits")
	return cmd
}

func lifecycleTargetWord(action string) string {
	if action == "stop" {
		return "stopped"
	}
	return "running"
}

func runAppsLifecycle(ctx context.Context, action string, newClient clientFactory, git localgit.Git, poll pollConfig, opts lifecycleOptions, out, errOut io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	creds, err := credentials.Load()
	if err != nil {
		return err
	}
	client := newClient(creds.AccessToken)
	if err := bindWorkspace(ctx, client, opts.sel.workspace, errOut); err != nil {
		return err
	}
	opts.sel.workspaceFlag, opts.sel.workspace = opts.sel.workspace, client.Workspace()

	app, err := resolveTargetApp(ctx, client, git, opts.sel, errOut)
	if err != nil {
		return err
	}
	if strings.TrimSpace(opts.sel.app) == "" {
		if app.Compute != nil && app.Compute.Name != "" {
			fmt.Fprintf(errOut, "Target: %q (compute %s)\n", app.Name, app.Compute.Name)
		} else {
			fmt.Fprintf(errOut, "Target: %q\n", app.Name)
		}
	}

	switch class := appStateClass(app.Status); {
	case action == "stop" && class == stateStopped:
		fmt.Fprintf(out, "%s%s is already stopped.\n", ui.Check(out), ui.Accent(out, strconv.Quote(app.Name)))
		return nil
	case action == "start" && class == stateRunning:
		fmt.Fprintf(out, "%s%s is already running.\n", ui.Check(out), ui.Accent(out, strconv.Quote(app.Name)))
		return nil
	}

	workspace := strings.TrimSpace(opts.sel.workspace)
	if err := client.SetAppState(ctx, app.UUID, "schedule_"+action, workspace); err != nil {
		if exitCodeOf(err) == exit.CodePermissionDenied {
			return exit.New(exit.CodePermissionDenied,
				"the token cannot change app state; it needs the apps:deploy permission ("+err.Error()+")")
		}
		return err
	}
	fmt.Fprintf(out, "%s scheduled for %s.\n", strings.ToUpper(action[:1])+action[1:], ui.Accent(out, strconv.Quote(app.Name)))

	if !opts.wait {
		return nil
	}
	// Ctrl-C only stops the watching: the action is already scheduled and
	// continues server-side, so it exits 0 like `lyngbak logs --follow`.
	wctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return waitForLifecycle(wctx, client, poll, action, app, workspace, opts.timeout, out, errOut)
}

// waitForLifecycle polls the app until it reaches the action's target
// state, a trouble state, or the timeout.
func waitForLifecycle(ctx context.Context, client *api.Client, poll pollConfig, action string, app *api.App, workspace string, timeout time.Duration, out, errOut io.Writer) error {
	target := stateRunning
	if action == "stop" {
		target = stateStopped
	}
	// The first poll after a restart can still show the old "running"; a
	// restart is done only once the app has left running and come back.
	seenNonRunning := action != "restart"
	deadline := poll.now().Add(timeout)
	last := ""
	lastPollNotFound := false
	consecutiveNotFound := 0
	spin := ui.StartSpinner(errOut, fmt.Sprintf("Waiting for %q to be %s...", app.Name, lifecycleTargetWord(action)), "Ctrl-C stops waiting")
	defer spin.Stop()

	for {
		current, err := client.GetAppInWorkspace(ctx, app.UUID, workspace)
		if ctx.Err() != nil {
			spin.Stop()
			return stoppedWaiting(action, app.Name, errOut)
		}
		// A transient 404 keeps polling, up to maxConsecutiveNotFound in a
		// row; only then is the app treated as gone.
		notFound := exitCodeOf(err) == exit.CodeNotFound
		lastPollNotFound = notFound
		if notFound {
			consecutiveNotFound++
			if consecutiveNotFound >= maxConsecutiveNotFound {
				return exit.New(exit.CodeNotFound, fmt.Sprintf(
					"app %q was not found %d polls in a row; it may have been deleted",
					app.Name, consecutiveNotFound))
			}
		} else {
			consecutiveNotFound = 0
		}
		switch {
		case err != nil && !isTransportError(err) && !notFound:
			return err
		case err == nil:
			state := current.Status
			if state != last {
				spin.Println("  state: " + ui.Status(errOut, state))
				last = state
			}
			class := appStateClass(state)
			if class == stateTrouble {
				spin.Fail()
				return exit.New(exit.CodeGeneral, fmt.Sprintf("app %q is %s", app.Name, state))
			}
			if class != stateRunning {
				seenNonRunning = true
			}
			if class == target && seenNonRunning {
				spin.Done()
				fmt.Fprintf(out, "%s%s is %s.\n", ui.Check(out), ui.Accent(out, strconv.Quote(app.Name)), lifecycleTargetWord(action))
				return nil
			}
		}
		if !poll.now().Before(deadline) {
			lastState := last
			if lastState == "" {
				lastState = "unknown"
			}
			if lastPollNotFound {
				lastState += "; last poll: app not found"
			}
			code := exit.CodeNetwork
			if lastPollNotFound {
				code = exit.CodeNotFound
			}
			return exit.New(code, fmt.Sprintf("timed out after %s waiting for %s (last state: %s); the %s was accepted; Lyngbak can take several minutes to report the new state, re-check with: lyngbak apps get %s",
				timeout, lifecycleTargetWord(action), lastState, action, app.Name))
		}
		if err := poll.sleep(ctx, poll.interval); err != nil {
			spin.Stop()
			return stoppedWaiting(action, app.Name, errOut)
		}
	}
}

func stoppedWaiting(action, name string, errOut io.Writer) error {
	fmt.Fprintf(errOut, "Stopped waiting; the %s continues in the background; check with: lyngbak apps get %s\n", action, name)
	return nil
}
