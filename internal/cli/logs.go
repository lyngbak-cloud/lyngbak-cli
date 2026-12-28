// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/loki"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/ui"
)

// lokiFactory builds a Loki querier from a bearer token (the test seam).
type lokiFactory func(token string) loki.Querier

// logsOptions holds the non-target flags for `lyngbak logs`.
type logsOptions struct {
	process    string
	tail       int
	since      string
	timestamps bool
	follow     bool
}

const (
	defaultLookback     = 7 * 24 * time.Hour // window when --since is unset, so --tail returns the last N lines even for a quiet app
	maxTail             = 5000
	defaultPollInterval = 2 * time.Second
)

// processPattern guards --process: it's interpolated into the LogQL
// selector, so it must be a safe process-name token (no quotes/expression).
var processPattern = regexp.MustCompile(`^[a-z0-9-]+$`)

func newLogsCmd() *cobra.Command {
	return newLogsCmdWith(
		func(t string) *api.Client { return api.NewClient(t) },
		localgit.New(),
		func(t string) loki.Querier { return loki.New(t) },
	)
}

func newLogsCmdWith(newClient clientFactory, git localgit.Git, newLoki lokiFactory) *cobra.Command {
	var sel appSelector
	var opts logsOptions

	cmd := &cobra.Command{
		Use:   "logs [APP]",
		Short: "Show a deployed app's runtime logs",
		Long: "Print the recent runtime logs of a Lyngbak app and exit.\n\n" +
			"Lines are prefixed with their process and instance (e.g. `web.tgwdl:`).\n" +
			appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				sel.app = args[0]
			}
			if !cmd.Flags().Changed("timestamps") {
				opts.timestamps = isTerminalWriter(cmd.OutOrStdout())
			}
			return runLogs(cmd.Context(), newClient, git, newLoki, sel, opts, cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	cmd.Flags().StringVarP(&sel.app, "app", "a", "", "App name or UUID (also reads $LYNGBAK_APP)")
	cmd.Flags().StringVarP(&sel.project, "project", "p", "", "Disambiguate by project name or UUID")
	cmd.Flags().StringVarP(&sel.workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	cmd.Flags().StringVar(&sel.remote, "remote", defaultRemote, "Git remote name to infer the app from")
	cmd.Flags().StringVar(&opts.process, "process", "", "Only show one process type (e.g. web, worker)")
	cmd.Flags().IntVarP(&opts.tail, "tail", "n", 100, "Max number of recent lines to show")
	cmd.Flags().StringVar(&opts.since, "since", "", "Show logs since a duration (e.g. 1h, 30m) or an RFC3339 time")
	cmd.Flags().BoolVarP(&opts.timestamps, "timestamps", "t", false, "Prepend each line with its timestamp (default on in a terminal; --timestamps=false turns it off)")
	cmd.Flags().BoolVarP(&opts.follow, "follow", "f", false, "Stream new logs continuously until interrupted (Ctrl-C)")
	return cmd
}

func runLogs(ctx context.Context, newClient clientFactory, git localgit.Git, newLoki lokiFactory, sel appSelector, opts logsOptions, out, errOut io.Writer) error {
	if ctx == nil {
		ctx = context.Background()
	}
	// Parse + validate inputs first; fail fast, before any network call.
	now := time.Now()
	start, err := parseSince(opts.since, now)
	if err != nil {
		return err
	}
	process := strings.TrimSpace(opts.process)
	if process != "" && !processPattern.MatchString(process) {
		return exit.New(exit.CodeUsage, "invalid --process "+process+"; must be lowercase, alphanumeric with hyphens (e.g. web, worker)")
	}

	creds, err := credentials.Load()
	if err != nil {
		return err
	}
	client := newClient(creds.AccessToken)
	if err := bindWorkspace(ctx, client, sel.workspace, errOut); err != nil {
		return err
	}
	sel.workspaceFlag, sel.workspace = sel.workspace, client.Workspace()

	app, err := resolveTargetApp(ctx, client, git, sel, errOut)
	if err != nil {
		return err
	}

	if app.LogStorage == "off" {
		printLogsNotStored(errOut, app.Name)
		return nil
	}

	q := newLoki(creds.AccessToken)
	selector := loki.AppSelector(app.Name, process)

	// Initial query: the recent backfill (newest `--tail` lines in the window).
	entries, err := q.QueryRange(ctx, loki.QueryOptions{
		Selector:    selector,
		Start:       start,
		End:         now,
		Limit:       clampTail(opts.tail),
		Direction:   "backward",
		AppName:     app.Name,
		WorkspaceID: client.Workspace(),
	})
	if err != nil {
		return err
	}

	if !opts.follow {
		if len(entries) == 0 {
			fmt.Fprintf(errOut, "No logs for %q in the selected window; the app may be idle. Try --since to widen the window.\n", app.Name)
			return nil
		}
		for _, e := range entries {
			printEntry(out, e, opts.timestamps)
		}
		return nil
	}

	// Follow: print the backfill, then poll forward until interrupted.
	// Ctrl-C is the expected way to stop a follow → clean exit (0).
	fctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	for _, e := range entries {
		printEntry(out, e, opts.timestamps)
	}
	lastTS, seen := watermark(entries, now)
	base := loki.QueryOptions{Selector: selector, Limit: maxTail, AppName: app.Name, WorkspaceID: client.Workspace()}
	watched := &storageWatch{Querier: q, client: client, appUUID: app.UUID, checked: now}
	err = followLoop(fctx, watched, base, defaultPollInterval, lastTS, seen, opts.timestamps, out)
	if errors.Is(err, errLogsNotStored) {
		printLogsNotStored(errOut, app.Name)
		return nil
	}
	return err
}

var errLogsNotStored = errors.New("logs are not stored")

var storageCheckInterval = 30 * time.Second

type storageWatch struct {
	loki.Querier
	client  *api.Client
	appUUID string
	checked time.Time
	off     bool
}

func (w *storageWatch) QueryRange(ctx context.Context, opts loki.QueryOptions) ([]loki.Entry, error) {
	if w.off {
		return nil, errLogsNotStored
	}
	entries, err := w.Querier.QueryRange(ctx, opts)
	if err != nil || time.Since(w.checked) < storageCheckInterval {
		return entries, err
	}
	w.checked = time.Now()
	if app, err := w.client.GetAppInWorkspace(ctx, w.appUUID, ""); err == nil {
		w.off = app.LogStorage == "off"
	}
	return entries, nil
}

func printLogsNotStored(errOut io.Writer, name string) {
	fmt.Fprintf(errOut, "Logs of %q are not stored: Lyngbak log storage is off for it. See where they go with: lyngbak log-receivers routing\n", name)
}

// followLoop polls Loki forward from lastTS every interval, printing only
// lines not already seen, until ctx is cancelled (Ctrl-C → nil/exit 0).
// Equal-timestamp boundary lines are deduped via the seen set so nothing
// duplicates or vanishes across the backfill→poll and poll→poll seams.
func followLoop(ctx context.Context, q loki.Querier, base loki.QueryOptions, interval time.Duration, lastTS time.Time, seen map[string]bool, timestamps bool, out io.Writer) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(interval):
		}
		opts := base
		opts.Start = lastTS // inclusive; refetched boundary lines are deduped via seen
		opts.End = time.Now()
		opts.Direction = "forward"
		entries, err := q.QueryRange(ctx, opts)
		if err != nil {
			if ctx.Err() != nil {
				return nil // cancelled mid-query
			}
			return err
		}
		for _, e := range entries {
			// Known, accepted limitation of poll-based follow: a line Loki
			// ingests out-of-order with a timestamp older than the current
			// watermark is skipped (we never re-query before lastTS). Rare in
			// practice; a true tail (websocket) would avoid it.
			if e.TS.Before(lastTS) {
				continue
			}
			id := identity(e)
			if e.TS.Equal(lastTS) {
				if seen[id] {
					continue
				}
			} else { // e.TS after lastTS → advance the watermark, reset the boundary set
				lastTS = e.TS
				seen = map[string]bool{}
			}
			printEntry(out, e, timestamps)
			seen[id] = true
			// Bound the boundary-dedup set: if a single nanosecond somehow
			// accumulates more identities than maxTail, drop the set (accepting
			// a negligible dup risk in that pathological case) so a long-lived
			// --follow can't grow memory without limit.
			if len(seen) > maxTail {
				seen = map[string]bool{id: true}
			}
		}
	}
}

// watermark returns the newest timestamp in entries and the set of line
// identities at that timestamp (entries are ascending). With no entries it
// falls back to `fallback` (follow from "now") and an empty set.
func watermark(entries []loki.Entry, fallback time.Time) (time.Time, map[string]bool) {
	if len(entries) == 0 {
		return fallback, map[string]bool{}
	}
	last := entries[len(entries)-1].TS
	seen := map[string]bool{}
	for i := len(entries) - 1; i >= 0 && entries[i].TS.Equal(last); i-- {
		seen[identity(entries[i])] = true
	}
	return last, seen
}

func identity(e loki.Entry) string {
	return e.Proc + "\x00" + e.Instance + "\x00" + e.Line
}

// printEntry renders one log entry as `proc.instance: line` (optionally
// timestamp-prefixed).
func printEntry(out io.Writer, e loki.Entry, timestamps bool) {
	prefix := e.Proc
	if e.Instance != "" {
		prefix += "." + e.Instance
	}
	prefix = ui.Accent(out, prefix+":")
	if timestamps {
		fmt.Fprintf(out, "%s %s %s\n", ui.Dim(out, e.TS.Format(time.RFC3339)), prefix, e.Line)
		return
	}
	fmt.Fprintf(out, "%s %s\n", prefix, e.Line)
}

// parseSince resolves --since into a start time: empty → defaultLookback
// ago; a Go duration (1h/30m) relative to now; or an RFC3339 timestamp.
func parseSince(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return now.Add(-defaultLookback), nil
	}
	if d, err := time.ParseDuration(s); err == nil {
		return now.Add(-d), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	return time.Time{}, exit.New(exit.CodeUsage, "invalid --since "+s+"; use a duration like 1h/30m or an RFC3339 time")
}

func clampTail(n int) int {
	if n <= 0 {
		return 100
	}
	if n > maxTail {
		return maxTail
	}
	return n
}
