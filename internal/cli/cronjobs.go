// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

const cronNameHelp = "NAME is the cron job's label, its generated name or its UUID."

// maxCronLabel is the API's length limit for a label.
const maxCronLabel = 255

// cronRunsKept is how long the API keeps a cron job's runs.
const cronRunsKept = "30 days"

// Without --follow the logs command reads the live stream until it goes
// quiet: the API keeps no stored cron job log. Vars so tests can shorten
// them.
var (
	cronLogsFirstWait = 15 * time.Second
	cronLogsQuiet     = 5 * time.Second
	// cronLogsTimedOut is called when a wait ends the read: quiet is true
	// after the quiet window, false after the first-line wait. Tests hook it.
	cronLogsTimedOut = func(quiet bool) {}
)

// cronExprPattern is the regex the API validates a cron expression
// against.
var cronExprPattern = func() *regexp.Regexp {
	const (
		minutes  = `([0-5]?[0-9])`
		hours    = `(2[0-3]|1[0-9]|[0-9])`
		days     = `(3[01]|[12][0-9]|0?[1-9])`
		months   = `(1[0-2]|0?[1-9]|JAN|FEB|MAR|APR|MAY|JUN|JUL|AUG|SEP|OCT|NOV|DEC)`
		weekdays = `([0-7]|SUN|MON|TUE|WED|THU|FRI|SAT)`
	)
	field := func(r string) string {
		return `(\*|\*/` + r + `|` + r + `(-` + r + `)?(,` + r + `(-` + r + `)?)*)`
	}
	return regexp.MustCompile(`^` + field(minutes) + `\s+` + field(hours) + `\s+` + field(days) + `\s+` + field(months) + `\s+` + field(weekdays) + `$`)
}()

// cronjobsDeps are the seams `lyngbak cronjobs` needs.
type cronjobsDeps struct{ appDeps }

func newCronjobsCmd() *cobra.Command {
	return newCronjobsCmdWith(func(t string) *api.Client { return api.NewClient(t) }, localgit.New(), isTTY)
}

func newCronjobsCmdWith(newClient clientFactory, git localgit.Git, interactive func(io.Reader) bool) *cobra.Command {
	d := cronjobsDeps{newAppDeps(newClient, git, interactive)}
	cmd := withJSON(&cobra.Command{
		Use:     "cronjobs [APP]",
		Aliases: []string{"cronjob", "cron"},
		Short:   "List and manage an app's cron jobs, their runs and logs",
		Long: "Create, list, change, pause, resume and delete the cron jobs of a Lyngbak app,\n" +
			"see the sizes a run can take and their prices, list recent runs and read a\n" +
			"run's logs. Without a subcommand, lists the app's cron jobs.\n\n" +
			cronNameHelp + "\n\n" + appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd, args)
		},
	})
	addAppTargetFlags(cmd, d.sel)
	cmd.AddCommand(d.newListCmd(), d.newCreateCmd(), d.newUpdateCmd(), d.newDeleteCmd(), d.newPauseCmd(), d.newResumeCmd(),
		d.newSizesCmd(), d.newRunsCmd(), d.newLogsCmd())
	return cmd
}

func (d cronjobsDeps) newListCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:     "list [APP]",
		Aliases: []string{"ls"},
		Short:   "List an app's cron jobs",
		Long: "List the cron jobs of a Lyngbak app: name, schedule, command, size, whether it\n" +
			"is active or paused, and its last run.\n\n" + appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd, args)
		},
	})
}

type cronCreateOptions struct {
	command, cron, every, at, minute, label, size, maxRun, overage string
	yes                                                            bool
}

func (d cronjobsDeps) newCreateCmd() *cobra.Command {
	var o cronCreateOptions
	cmd := &cobra.Command{
		Use:   "create [APP] --command CMD (--cron EXPR | --every 10m|hourly|daily)",
		Short: "Create a cron job",
		Long: "Create a cron job that runs CMD in the app's image on a schedule.\n\n" +
			"The schedule is exactly one of:\n" +
			"  --cron EXPR        a five-field cron expression, e.g. \"0 3 * * 1\"\n" +
			"  --every 10m        every 10 minutes\n" +
			"  --every hourly     every hour, at --minute MM (default 00)\n" +
			"  --every daily      every day, at --at HH:MM (24-hour, default 00:00)\n\n" +
			"--size picks the CPU and RAM each run gets (see `lyngbak cronjobs sizes`); by\n" +
			"default the smallest size with at least the app's RAM. Runs are billed for\n" +
			"the time they take at their size's price, which is shown before the cron job\n" +
			"is created. --max-run stops a run that takes longer (e.g. 30m, at most 24h).\n" +
			"--overage says what happens once the compute's included cron minutes are\n" +
			"used up: pause (default) until the next renewal, or bill each further run.\n\n" +
			"Asks for confirmation; --yes skips the prompt (required without a terminal).\n" +
			"The label defaults to the command.\n\n" + appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.create(cmd, args, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.command, "command", "", "Shell command each run executes (required)")
	f.StringVar(&o.cron, "cron", "", "Cron expression, e.g. \"*/15 * * * *\"")
	f.StringVar(&o.every, "every", "", "Fixed interval: 10m, hourly or daily")
	f.StringVar(&o.at, "at", "", "Time of a daily job, HH:MM (24-hour)")
	f.StringVar(&o.minute, "minute", "", "Minute of an hourly job, 0-59")
	f.StringVar(&o.label, "label", "", "Display name (default: the command)")
	f.StringVar(&o.size, "size", "", "Size code each run gets (see `lyngbak cronjobs sizes`)")
	f.StringVar(&o.maxRun, "max-run", "", "Stop a run after this long, e.g. 90s, 30m, 2h (at most 24h)")
	f.StringVar(&o.overage, "overage", "", "Past the included cron minutes: "+strings.Join(api.CronOverages, " or "))
	f.BoolVarP(&o.yes, "yes", "y", false, "Create without asking")
	return cmd
}

type cronUpdateOptions struct {
	command, label, size, maxRun, overage string
	yes                                   bool
}

func (d cronjobsDeps) newUpdateCmd() *cobra.Command {
	var o cronUpdateOptions
	cmd := &cobra.Command{
		Use:   "update NAME [APP]",
		Short: "Change a cron job's command, label, size, run limit or overage",
		Long: "Change the settings of a cron job; the output lists what changed.\n\n" +
			"--max-run none removes the run limit. The schedule cannot be changed through\n" +
			"the API: delete the cron job and create it again with the new schedule.\n\n" +
			"A change that can raise the bill (a pricier --size, or --overage bill) shows\n" +
			"the price and asks; --yes skips the prompt (required without a terminal).\n\n" +
			cronNameHelp + "\n\n" + appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.update(cmd, args, o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.command, "command", "", "New shell command")
	f.StringVar(&o.label, "label", "", "New display name")
	f.StringVar(&o.size, "size", "", "New size code (see `lyngbak cronjobs sizes`)")
	f.StringVar(&o.maxRun, "max-run", "", "New run limit, e.g. 30m (at most 24h), or none")
	f.StringVar(&o.overage, "overage", "", "Past the included cron minutes: "+strings.Join(api.CronOverages, " or "))
	f.BoolVarP(&o.yes, "yes", "y", false, "Apply a price increase without asking")
	return cmd
}

func (d cronjobsDeps) newDeleteCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete NAME [APP]",
		Aliases: []string{"rm", "remove"},
		Short:   "Delete a cron job",
		Long: "Delete a cron job and its run history; it stops running immediately. Asks\n" +
			"for confirmation; --yes skips the prompt (required without a terminal).\n\n" +
			cronNameHelp + "\n\n" + appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, job, err := d.targetJob(cmd, args)
			if err != nil {
				return err
			}
			if err := confirmDestructive(cmd, t.client, d.interactive, yes, destructive{
				verb: "delete", what: "cron job " + cronLabel(job), target: fmt.Sprintf("app %q", t.app.Name),
				items: []string{"schedule: " + cronSchedule(job), "command: " + job.Command, "its run history is deleted with it"},
			}); err != nil {
				return err
			}
			if err := t.client.DeleteCronJob(t.ctx, t.app.UUID, job.UUID); err != nil {
				return maybeDone(err, "deleted", "lyngbak cronjobs "+t.app.Name)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted cron job %s from app %q.\n", cronLabel(job), t.app.Name)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Delete without asking")
	return cmd
}

func (d cronjobsDeps) newPauseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "pause NAME [APP]",
		Short: "Stop a cron job from starting new runs",
		Long: "Pause a cron job: it starts no new runs and is not billed. A run under way\n" +
			"finishes on its own. Resume it with `lyngbak cronjobs resume`.\n\n" + cronNameHelp + "\n\n" + appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, job, err := d.targetJob(cmd, args)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if job.Suspended {
				fmt.Fprintf(out, "Cron job %s of app %q is already paused.\n", cronLabel(job), t.app.Name)
				return nil
			}
			if _, err := t.client.PauseCronJob(t.ctx, t.app.UUID, job.UUID); err != nil {
				return maybeDone(err, "paused", "lyngbak cronjobs "+t.app.Name)
			}
			fmt.Fprintf(out, "Paused cron job %s of app %q.\n", cronLabel(job), t.app.Name)
			if cronRunning(job) {
				fmt.Fprintln(cmd.ErrOrStderr(), "The run under way finishes on its own.")
			}
			return nil
		},
	}
}

func (d cronjobsDeps) newResumeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "resume NAME [APP]",
		Short: "Let a paused cron job run again",
		Long: "Resume a paused cron job so it runs on its schedule again. A cron job paused\n" +
			"because the compute's included cron minutes are used up stays paused until\n" +
			"the next renewal; to run it now, set: lyngbak cronjobs update NAME --overage bill\n\n" +
			cronNameHelp + "\n\n" + appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, job, err := d.targetJob(cmd, args)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if !job.Suspended {
				fmt.Fprintf(out, "Cron job %s of app %q is not paused.\n", cronLabel(job), t.app.Name)
				return nil
			}
			if _, err := t.client.ResumeCronJob(t.ctx, t.app.UUID, job.UUID); err != nil {
				if api.StatusCode(err) == http.StatusUnprocessableEntity {
					return exit.Wrap(exitCodeOf(err), fmt.Errorf("%w; to run it before the renewal, set: lyngbak cronjobs update %s %s --overage bill", err, cronRef(job), t.app.Name))
				}
				return maybeDone(err, "resumed", "lyngbak cronjobs "+t.app.Name)
			}
			fmt.Fprintf(out, "Resumed cron job %s of app %q.\n", cronLabel(job), t.app.Name)
			return nil
		},
	}
}

func (d cronjobsDeps) newSizesCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:   "sizes [APP]",
		Short: "List the sizes a cron job run can take, with prices",
		Long: "List the sizes the app's cron job runs can take: CPU, RAM and the price of a\n" +
			"minute of run time. They follow the app's CPU class (hobby or pro). Use the ID\n" +
			"with --size.\n\n" + appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := d.target(cmd, args)
			if err != nil {
				return err
			}
			sizes, err := t.client.ListCronSizes(t.ctx, t.app.UUID)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, sizes)
			}
			out := cmd.OutOrStdout()
			if len(sizes) == 0 {
				fmt.Fprintf(out, "No cron job sizes are available for app %q.\n", t.app.Name)
				return nil
			}
			tbl := output.NewTable([]string{"id", "tier", "cpu", "ram", "price"})
			for _, s := range sizes {
				tbl.Row(s.ID, s.Tier, formatCPU(s.CPU), formatMiB(float64(s.RAMMB)), cronPrice(s.CentsPerMinute))
			}
			return tbl.Render(out)
		},
	})
}

func (d cronjobsDeps) newRunsCmd() *cobra.Command {
	var limit, page int
	cmd := withJSON(&cobra.Command{
		Use:   "runs NAME [APP]",
		Short: "List a cron job's recent runs",
		Long: "List the runs of a cron job from the last " + cronRunsKept + ", newest first: when each\n" +
			"started, how it ended, its exit code, how long it took and why it ended.\n" +
			"--limit sets how many per page (at most 100), --page which page.\n\n" +
			cronNameHelp + "\n\n" + appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if limit < 1 || limit > 100 {
				return exit.New(exit.CodeUsage, fmt.Sprintf("invalid --limit %d; must be from 1 to 100", limit))
			}
			if page < 1 {
				return exit.New(exit.CodeUsage, fmt.Sprintf("invalid --page %d; must be 1 or more", page))
			}
			t, job, err := d.targetJob(cmd, args)
			if err != nil {
				return err
			}
			return printCronRuns(cmd, t, job, page, limit)
		},
	})
	cmd.Flags().IntVarP(&limit, "limit", "n", 20, "Runs per page, 1-100")
	cmd.Flags().IntVar(&page, "page", 1, "Page number")
	return cmd
}

func (d cronjobsDeps) newLogsCmd() *cobra.Command {
	var follow bool
	cmd := &cobra.Command{
		Use:   "logs NAME [APP]",
		Short: "Print the logs of a cron job's latest run",
		Long: "Print the output of the cron job's latest run. Lyngbak keeps no stored cron\n" +
			"log: the output is read from the run while its pod exists, and printing stops\n" +
			"once nothing more arrives for a few seconds.\n\n" +
			"--follow streams a running job's output until the run ends or you press\n" +
			"Ctrl-C (which exits 0; the run continues). A job that is not running prints\n" +
			"its last run's output instead of waiting for the next run.\n\n" +
			cronNameHelp + "\n\n" + appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, job, err := d.targetJob(cmd, args)
			if err != nil {
				return err
			}
			return cronLogs(cmd, t, job, follow)
		},
	}
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "Stream a running job's output until the run ends (Ctrl-C stops)")
	return cmd
}

func (d cronjobsDeps) list(cmd *cobra.Command, args []string) error {
	t, err := d.target(cmd, args)
	if err != nil {
		return err
	}
	jobs, err := t.client.ListCronJobs(t.ctx, t.app.UUID)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, jobs)
	}
	out := cmd.OutOrStdout()
	if len(jobs) == 0 {
		fmt.Fprintf(out, "App %q has no cron jobs; create one with: lyngbak cronjobs create %s --command CMD --every hourly\n", t.app.Name, t.app.Name)
		return nil
	}
	tbl := output.NewTable([]string{"name", "schedule", "command", "size", "status", "last run"})
	for _, j := range jobs {
		tbl.Row(dash(cronRef(j)), cronSchedule(j), dash(truncateRunes(j.Command, 40)), dash(j.Size), cronStatus(j), cronLastRun(j))
	}
	return tbl.Render(out)
}

func (d cronjobsDeps) create(cmd *cobra.Command, args []string, o cronCreateOptions) error {
	req, err := buildCronCreate(o)
	if err != nil {
		return err
	}
	t, err := d.target(cmd, args)
	if err != nil {
		return err
	}
	sizes, err := t.client.ListCronSizes(t.ctx, t.app.UUID)
	if err != nil {
		return err
	}
	var size *api.CronSize
	if req.Size != "" {
		if size, err = findCronSize(sizes, req.Size, t.app.Name); err != nil {
			return err
		}
		req.Size = size.ID
	} else if size = defaultCronSize(sizes, t.app.RAMSize); size != nil {
		// Sent explicitly so the size billed is the one whose price was shown.
		req.Size = size.ID
	}

	schedule := cronSchedule(requestedCronJob(req))
	summary := fmt.Sprintf("Cron job %q on app %q: %s, runs: %s\n", req.Label, t.app.Name, schedule, req.Command)
	if size != nil {
		summary += fmt.Sprintf("Each run: %s at %s of run time.", cronSizeDesc(*size), cronPrice(size.CentsPerMinute))
	} else {
		summary += "Each run: the size Lyngbak picks for the app's RAM (see: lyngbak cronjobs sizes " + t.app.Name + ")."
	}
	if note := includedCronMinutes(t); note != "" {
		summary += "\n" + note
	}
	if req.Overage == "bill" {
		summary += "\nRuns past the compute's included cron minutes are billed."
	}
	errOut := cmd.ErrOrStderr()
	if err := confirmSpend(summary, "Create the cron job?", o.yes, d.interactive, cmd.InOrStdin(), errOut); err != nil {
		return err
	}
	job, err := t.client.CreateCronJob(t.ctx, t.app.UUID, req)
	if err != nil {
		return maybeDone(err, "created", "lyngbak cronjobs "+t.app.Name)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Created cron job %s on app %q: %s.\n", cronLabel(*job), t.app.Name, cronSchedule(*job))
	if job.Suspended {
		fmt.Fprintf(errOut, "It starts paused: the compute's included cron minutes are used up until the next renewal. To run it now, set: lyngbak cronjobs update %s %s --overage bill\n", cronRef(*job), t.app.Name)
	}
	return nil
}

// includedCronMinutes says how many cron minutes the app's compute
// includes, which runs use before any per-minute price applies. "" for an
// app on Usage Billing, or when the compute can't be read: the note only
// adds context to the price already shown.
func includedCronMinutes(t *appTarget) string {
	m := t.app.Compute
	if m == nil || m.UUID == "" || onUsageBilling(t.app) {
		return ""
	}
	r, err := t.client.GetResource(t.ctx, m.UUID)
	if err != nil || r.CronMinutes == nil {
		return ""
	}
	c := r.CronMinutes
	return fmt.Sprintf("Compute %s includes %s cron minutes per billing period (%s left); runs use them before the per-minute price applies.",
		dash(m.Name), formatAmount(c.Included), formatAmount(c.Remaining))
}

// buildCronCreate validates the create flags as the API does, before any
// request.
func buildCronCreate(o cronCreateOptions) (api.CreateCronJobRequest, error) {
	req := api.CreateCronJobRequest{Command: strings.TrimSpace(o.command)}
	if req.Command == "" {
		return req, exit.New(exit.CodeUsage, "--command is required; the shell command each run executes")
	}
	cron, every := strings.TrimSpace(o.cron), strings.TrimSpace(o.every)
	at, minute := strings.TrimSpace(o.at), strings.TrimSpace(o.minute)
	switch {
	case cron != "" && every != "":
		return req, exit.New(exit.CodeUsage, "pass either --cron or --every, not both")
	case cron == "" && every == "":
		return req, exit.New(exit.CodeUsage, "a schedule is required; pass --cron EXPR or --every 10m|hourly|daily")
	case cron != "":
		if at != "" || minute != "" {
			return req, exit.New(exit.CodeUsage, "--at and --minute go with --every; put the time in the --cron expression")
		}
		cron = strings.Join(strings.Fields(cron), " ")
		if !cronExprPattern.MatchString(cron) {
			return req, exit.New(exit.CodeUsage, fmt.Sprintf("invalid --cron %q; expected five fields: minute hour day-of-month month day-of-week, e.g. \"0 3 * * *\"", o.cron))
		}
		req.ScheduleType, req.Cron = "cron", cron
	default:
		interval, err := parseCronEvery(every)
		if err != nil {
			return req, err
		}
		req.ScheduleType, req.IntervalType = "interval", interval
		switch interval {
		case "every_10_minutes":
			if at != "" || minute != "" {
				return req, exit.New(exit.CodeUsage, "--at and --minute do not apply to --every 10m")
			}
		case "hourly":
			if at != "" {
				return req, exit.New(exit.CodeUsage, "--at goes with --every daily; for an hourly job pass --minute MM")
			}
			if minute != "" {
				m, err := strconv.Atoi(minute)
				if err != nil || m < 0 || m > 59 {
					return req, exit.New(exit.CodeUsage, fmt.Sprintf("invalid --minute %q; must be from 0 to 59", o.minute))
				}
				req.Minute = strconv.Itoa(m)
			}
		case "daily":
			if minute != "" {
				return req, exit.New(exit.CodeUsage, "--minute goes with --every hourly; for a daily job pass --at HH:MM")
			}
			if at != "" {
				h, m, ok := parseClock(at)
				if !ok {
					return req, exit.New(exit.CodeUsage, fmt.Sprintf("invalid --at %q; expected HH:MM, 24-hour, e.g. 03:30", o.at))
				}
				req.DailyTime = fmt.Sprintf("%02d:%02d", h, m)
			}
		}
	}
	req.Label = strings.TrimSpace(o.label)
	if req.Label == "" {
		req.Label = req.Command
		if r := []rune(req.Command); len(r) > maxCronLabel {
			req.Label = strings.TrimSpace(string(r[:maxCronLabel]))
		}
	}
	if err := checkCronLabel(req.Label); err != nil {
		return req, err
	}
	req.Size = strings.TrimSpace(o.size)
	if o.maxRun != "" {
		secs, _, err := parseMaxRun(o.maxRun, false)
		if err != nil {
			return req, err
		}
		req.MaxRunSeconds = &secs
	}
	if o.overage != "" {
		ov, err := parseOverage(o.overage)
		if err != nil {
			return req, err
		}
		req.Overage = ov
	}
	return req, nil
}

func (d cronjobsDeps) update(cmd *cobra.Command, args []string, o cronUpdateOptions) error {
	f := cmd.Flags()
	var req api.UpdateCronJobRequest
	if f.Changed("command") {
		c := strings.TrimSpace(o.command)
		if c == "" {
			return exit.New(exit.CodeUsage, "--command cannot be empty")
		}
		req.Command = &c
	}
	if f.Changed("label") {
		l := strings.TrimSpace(o.label)
		if err := checkCronLabel(l); err != nil {
			return err
		}
		req.Label = &l
	}
	if f.Changed("size") {
		s := strings.TrimSpace(o.size)
		if s == "" {
			return exit.New(exit.CodeUsage, "--size cannot be empty; see: lyngbak cronjobs sizes")
		}
		req.Size = &s
	}
	if f.Changed("max-run") {
		secs, none, err := parseMaxRun(o.maxRun, true)
		if err != nil {
			return err
		}
		req.ClearMaxRun = none
		if !none {
			req.MaxRunSeconds = &secs
		}
	}
	if f.Changed("overage") {
		ov, err := parseOverage(o.overage)
		if err != nil {
			return err
		}
		req.Overage = &ov
	}
	if req.Command == nil && req.Label == nil && req.Size == nil && req.MaxRunSeconds == nil && !req.ClearMaxRun && req.Overage == nil {
		return exit.New(exit.CodeUsage, "nothing to change; pass --command, --label, --size, --max-run or --overage. "+
			"The schedule cannot be changed: delete the cron job and create it again")
	}

	t, job, err := d.targetJob(cmd, args)
	if err != nil {
		return err
	}
	var oldSize, newSize *api.CronSize
	if req.Size != nil {
		sizes, err := t.client.ListCronSizes(t.ctx, t.app.UUID)
		if err != nil {
			return err
		}
		if newSize, err = findCronSize(sizes, *req.Size, t.app.Name); err != nil {
			return err
		}
		*req.Size = newSize.ID
		for i := range sizes {
			if strings.EqualFold(sizes[i].ID, job.Size) {
				oldSize = &sizes[i]
			}
		}
	}
	out := cmd.OutOrStdout()
	if !cronUpdateChanges(job, req) {
		fmt.Fprintf(out, "Cron job %s of app %q already has these settings; nothing changed.\n", cronLabel(job), t.app.Name)
		return nil
	}
	if lines := cronSpendLines(job, req, oldSize, newSize); len(lines) > 0 {
		summary := fmt.Sprintf("About to change cron job %s of app %q:\n  %s", cronLabel(job), t.app.Name, strings.Join(lines, "\n  "))
		if err := confirmSpend(summary, "Apply the change?", o.yes, d.interactive, cmd.InOrStdin(), cmd.ErrOrStderr()); err != nil {
			return err
		}
	}
	updated, err := t.client.UpdateCronJob(t.ctx, t.app.UUID, job.UUID, req)
	if err != nil {
		return maybeDone(err, "updated", "lyngbak cronjobs "+t.app.Name)
	}
	fmt.Fprintf(out, "Updated cron job %s of app %q:\n", cronLabel(*updated), t.app.Name)
	change := func(field, from, to string) {
		if from != to {
			fmt.Fprintf(out, "  %s: %s → %s\n", field, dash(from), dash(to))
		}
	}
	change("label", job.Label, updated.Label)
	change("command", job.Command, updated.Command)
	if req.Size != nil {
		from, to := job.Size, updated.Size
		if oldSize != nil {
			from += " (" + cronPrice(oldSize.CentsPerMinute) + ")"
		}
		if newSize != nil && strings.EqualFold(newSize.ID, updated.Size) {
			to += " (" + cronPrice(newSize.CentsPerMinute) + ")"
		}
		change("size", from, to)
	}
	change("max run", formatMaxRun(job.MaxRunSeconds), formatMaxRun(updated.MaxRunSeconds))
	change("overage", job.Overage, updated.Overage)
	if req.Overage != nil && updated.Overage != *req.Overage {
		fmt.Fprintf(cmd.ErrOrStderr(), "Lyngbak did not apply --overage %s: it only applies on a compute with included cron minutes, outside an enterprise contract.\n", *req.Overage)
	}
	return nil
}

// cronSpendLines describes the parts of an update that can raise the bill:
// a size whose per-minute price is higher or unknown, and turning on
// billing past the included minutes.
func cronSpendLines(job api.CronJob, req api.UpdateCronJobRequest, oldSize, newSize *api.CronSize) []string {
	var lines []string
	if req.Size != nil && newSize != nil && !strings.EqualFold(newSize.ID, job.Size) {
		var oldPrice *float64
		if oldSize != nil {
			oldPrice = oldSize.CentsPerMinute
		}
		pricier := newSize.CentsPerMinute == nil || oldPrice == nil || *newSize.CentsPerMinute > *oldPrice
		if pricier {
			lines = append(lines, fmt.Sprintf("size: %s (%s) → %s, each run billed at %s of run time", dash(job.Size), cronPrice(oldPrice), cronSizeDesc(*newSize), cronPrice(newSize.CentsPerMinute)))
		}
	}
	if req.Overage != nil && *req.Overage == "bill" && job.Overage != "bill" {
		lines = append(lines, "overage: runs past the compute's included cron minutes are billed instead of pausing")
	}
	return lines
}

// cronUpdateChanges reports whether req sets anything to a value other
// than the job's current one.
func cronUpdateChanges(job api.CronJob, req api.UpdateCronJobRequest) bool {
	switch {
	case req.Command != nil && *req.Command != job.Command,
		req.Label != nil && *req.Label != job.Label,
		req.Size != nil && !strings.EqualFold(*req.Size, job.Size),
		req.Overage != nil && *req.Overage != job.Overage,
		req.ClearMaxRun && job.MaxRunSeconds != nil,
		req.MaxRunSeconds != nil && (job.MaxRunSeconds == nil || *job.MaxRunSeconds != *req.MaxRunSeconds):
		return true
	}
	return false
}

func printCronRuns(cmd *cobra.Command, t *appTarget, job api.CronJob, page, limit int) error {
	p, err := t.client.ListCronRuns(t.ctx, t.app.UUID, job.UUID, page, limit)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	total := p.Pagination.Total
	if jsonOutput(cmd) {
		return printJSON(cmd, p.Runs)
	}
	if len(p.Runs) == 0 {
		if page > 1 && total > 0 {
			fmt.Fprintf(out, "No runs on page %d; cron job %s has %s.\n", page, cronLabel(job), count(total, "run", "runs"))
		} else {
			fmt.Fprintf(out, "Cron job %s has no runs in the last %s.\n", cronLabel(job), cronRunsKept)
		}
		return nil
	}
	tbl := output.NewTable([]string{"started", "status", "exit", "duration", "reason"})
	for _, r := range p.Runs {
		exitCode := "-"
		if r.ExitCode != nil {
			exitCode = strconv.Itoa(*r.ExitCode)
		}
		tbl.Row(formatTimestamp(r.StartedAt), r.Status, exitCode, runDuration(r), runReason(r))
	}
	if err := tbl.Render(out); err != nil {
		return err
	}
	first := (page-1)*limit + 1
	last := first + len(p.Runs) - 1
	if last < total {
		fmt.Fprintf(cmd.ErrOrStderr(), "Showing runs %d–%d of %d; next page: lyngbak cronjobs runs %s %s --page %d --limit %d\n",
			first, last, total, cronRef(job), t.app.Name, page+1, limit)
	}
	return nil
}

// cronLogs prints the latest run's output: log lines to stdout, notes to
// stderr. Without follow, or for a job that is not running, it stops once
// the stream has been quiet for cronLogsQuiet.
func cronLogs(cmd *cobra.Command, t *appTarget, job api.CronJob, follow bool) error {
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	if job.LastJobName == "" {
		return exit.New(exit.CodeNotFound, fmt.Sprintf("cron job %s has not run yet; its logs are available after its first run", cronLabel(job)))
	}
	running := cronRunning(job)
	// last_job_status can lag or read "unknown" while a run is going; the
	// newest run says whether one is running now.
	if !running {
		if page, err := t.client.ListCronRuns(t.ctx, t.app.UUID, job.UUID, 1, 1); err == nil && len(page.Runs) > 0 && page.Runs[0].Status == "running" {
			running = true
		}
	}
	if follow && !running {
		fmt.Fprintf(errOut, "Cron job %s is not running (%s); showing its last run's output.\n", cronLabel(job), cronLastRun(job))
		follow = false
	}

	ctx, stop := signal.NotifyContext(t.ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var quiet *time.Timer
	var events, lines atomic.Int64
	var timedOut atomic.Bool
	if !follow {
		quiet = time.AfterFunc(cronLogsFirstWait, func() {
			timedOut.Store(true)
			cronLogsTimedOut(events.Load() > 0)
			cancel()
		})
		defer quiet.Stop()
	}
	var streamErr string
	err := t.client.StreamCronJobLogs(sctx, t.app.UUID, job.UUID, func(ev api.CronLogEvent) error {
		events.Add(1)
		if quiet != nil {
			quiet.Reset(cronLogsQuiet)
		}
		if ev.Error != "" {
			streamErr = ev.Error
			return nil
		}
		lines.Add(1)
		fmt.Fprintln(out, strings.TrimSuffix(ev.Log, "\n"))
		return nil
	})
	if ctx.Err() != nil {
		return nil
	}
	if err != nil && sctx.Err() == nil {
		return err
	}
	if streamErr != "" {
		return exit.New(exit.CodeGeneral, fmt.Sprintf("cron log stream failed: %s; a run's output can be read only while its pod exists; see how it ended with: lyngbak cronjobs runs %s %s",
			streamErrorText(streamErr), cronRef(job), t.app.Name))
	}
	if !follow && timedOut.Load() && lines.Load() == 0 {
		fmt.Fprintf(errOut, "No output arrived within %s; the run's pod may be gone or silent; see how it ended with: lyngbak cronjobs runs %s %s\n",
			cronLogsFirstWait, cronRef(job), t.app.Name)
	}
	switch {
	case follow:
		fmt.Fprintf(errOut, "The run ended; see how with: lyngbak cronjobs runs %s %s\n", cronRef(job), t.app.Name)
	case running:
		fmt.Fprintf(errOut, "The run is still going; follow it with: lyngbak cronjobs logs %s %s --follow\n", cronRef(job), t.app.Name)
	}
	return nil
}

// targetJob resolves the app from args[1:] and finds the cron job args[0]
// names.
func (d cronjobsDeps) targetJob(cmd *cobra.Command, args []string) (*appTarget, api.CronJob, error) {
	ident := strings.TrimSpace(args[0])
	if ident == "" {
		return nil, api.CronJob{}, exit.New(exit.CodeUsage, "name the cron job; its label, name or UUID")
	}
	t, err := d.target(cmd, args[1:])
	if err != nil {
		return nil, api.CronJob{}, err
	}
	jobs, err := t.client.ListCronJobs(t.ctx, t.app.UUID)
	if err != nil {
		return nil, api.CronJob{}, err
	}
	job, err := findCronJob(jobs, ident, t.app.Name)
	if err != nil {
		return nil, api.CronJob{}, err
	}
	// An empty UUID would address /cronjobs//… paths.
	if job.UUID == "" {
		return nil, api.CronJob{}, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: cron job has no uuid")
	}
	return t, job, nil
}

// findCronJob matches ident against UUIDs and generated names first, which
// are unique, then labels.
func findCronJob(jobs []api.CronJob, ident, appName string) (api.CronJob, error) {
	for _, j := range jobs {
		if strings.EqualFold(j.UUID, ident) || strings.EqualFold(j.Name, ident) {
			return j, nil
		}
	}
	var matches []api.CronJob
	for _, j := range jobs {
		if strings.EqualFold(j.Label, ident) {
			matches = append(matches, j)
		}
	}
	switch len(matches) {
	case 0:
		return api.CronJob{}, exit.New(exit.CodeNotFound, fmt.Sprintf("app %q has no cron job %q; list them with: lyngbak cronjobs %s", appName, ident, appName))
	case 1:
		return matches[0], nil
	}
	names := make([]string, len(matches))
	for i, m := range matches {
		names[i] = m.Name
	}
	return api.CronJob{}, exit.New(exit.CodeUsage, fmt.Sprintf("%d cron jobs of app %q are labelled %q; name one by its name: %s", len(matches), appName, ident, strings.Join(names, ", ")))
}

func findCronSize(sizes []api.CronSize, id, appName string) (*api.CronSize, error) {
	ids := make([]string, len(sizes))
	for i := range sizes {
		if strings.EqualFold(sizes[i].ID, id) {
			return &sizes[i], nil
		}
		ids[i] = sizes[i].ID
	}
	return nil, exit.New(exit.CodeUsage, fmt.Sprintf("invalid --size %q for app %q; choose one of: %s", id, appName, strings.Join(ids, ", ")))
}

// defaultCronSize is the size the API defaults a new cron job to: the
// smallest with at least the app's RAM, else the largest. nil when the
// app's RAM is unknown.
func defaultCronSize(sizes []api.CronSize, appRAMMiB float64) *api.CronSize {
	if appRAMMiB <= 0 || len(sizes) == 0 {
		return nil
	}
	var best *api.CronSize
	for i := range sizes {
		s := &sizes[i]
		if float64(s.RAMMB) < appRAMMiB {
			continue
		}
		if best == nil || s.RAMMB < best.RAMMB || (s.RAMMB == best.RAMMB && s.CPU < best.CPU) {
			best = s
		}
	}
	if best == nil {
		best = &sizes[len(sizes)-1]
	}
	return best
}

func parseCronEvery(s string) (string, error) {
	switch strings.ToLower(s) {
	case "10m", "10min", "10mins", "10minutes", "every_10_minutes":
		return "every_10_minutes", nil
	case "hourly", "hour", "1h":
		return "hourly", nil
	case "daily", "day", "24h":
		return "daily", nil
	}
	return "", exit.New(exit.CodeUsage, fmt.Sprintf("invalid --every %q; must be 10m, hourly or daily (or use --cron EXPR)", s))
}

// parseMaxRun reads a run limit: whole seconds ("600") or a duration
// ("30m", "1h30m"), from 1 second to 24 hours. allowNone accepts "none"
// (or 0) to remove the limit.
func parseMaxRun(s string, allowNone bool) (secs int, none bool, err error) {
	v := strings.ToLower(strings.TrimSpace(s))
	if allowNone && (v == "none" || v == "0") {
		return 0, true, nil
	}
	bad := func() (int, bool, error) {
		msg := fmt.Sprintf("invalid --max-run %q; give whole seconds or a duration like 90s, 30m or 2h, at most 24h", s)
		if allowNone {
			msg += ", or none to remove the limit"
		}
		return 0, false, exit.New(exit.CodeUsage, msg)
	}
	if n, perr := strconv.Atoi(v); perr == nil {
		if n < 1 || n > api.CronMaxRunSeconds {
			return bad()
		}
		return n, false, nil
	}
	d, perr := time.ParseDuration(v)
	if perr != nil || d%time.Second != 0 || d < time.Second || d > time.Duration(api.CronMaxRunSeconds)*time.Second {
		return bad()
	}
	return int(d / time.Second), false, nil
}

func parseOverage(s string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(s))
	if !slices.Contains(api.CronOverages, v) {
		return "", exit.New(exit.CodeUsage, fmt.Sprintf("invalid --overage %q; must be %s", s, strings.Join(api.CronOverages, " or ")))
	}
	return v, nil
}

func checkCronLabel(l string) error {
	if l == "" {
		return exit.New(exit.CodeUsage, "--label cannot be empty")
	}
	if n := len([]rune(l)); n > maxCronLabel {
		return exit.New(exit.CodeUsage, fmt.Sprintf("--label is too long (%d characters, at most %d)", n, maxCronLabel))
	}
	return nil
}

// requestedCronJob is the cron job a create request describes, for
// rendering its schedule before it exists.
func requestedCronJob(req api.CreateCronJobRequest) api.CronJob {
	j := api.CronJob{ScheduleType: req.ScheduleType, IntervalType: req.IntervalType, CronExpression: req.Cron, Minute: api.FlexString(req.Minute)}
	if h, m, ok := strings.Cut(req.DailyTime, ":"); ok {
		j.Hour, j.Minute = api.FlexString(h), api.FlexString(m)
	}
	return j
}

// cronSchedule renders a schedule readably: "every 10 minutes", "hourly at
// :05", "daily at 03:30", or the cron expression.
func cronSchedule(j api.CronJob) string {
	if j.ScheduleType == "interval" || (j.ScheduleType == "" && j.IntervalType != "") {
		switch j.IntervalType {
		case "every_10_minutes":
			return "every 10 minutes"
		case "hourly":
			if m, ok := clockField(j.Minute, 59); ok {
				return fmt.Sprintf("hourly at :%02d", m)
			}
		case "daily":
			h, hok := clockField(j.Hour, 23)
			m, mok := clockField(j.Minute, 59)
			if hok && mok {
				return fmt.Sprintf("daily at %02d:%02d", h, m)
			}
		}
	}
	return dash(j.CronExpression)
}

// clockField reads an hour or minute setting; an absent one is 0, as the
// API defaults it.
func clockField(s api.FlexString, max int) (int, bool) {
	v := strings.TrimSpace(string(s))
	if v == "" {
		return 0, true
	}
	n, err := strconv.Atoi(v)
	return n, err == nil && n >= 0 && n <= max
}

func cronStatus(j api.CronJob) string {
	if j.Suspended {
		return "paused"
	}
	return "active"
}

// cronRunning reports whether the latest run is still going.
func cronRunning(j api.CronJob) bool {
	switch strings.ToLower(j.LastJobStatus) {
	case "running", "active":
		return true
	}
	return false
}

func cronLastRun(j api.CronJob) string {
	if j.LastJobRunAt == "" && j.LastJobStatus == "" {
		return "never"
	}
	return strings.TrimSpace(formatTimestamp(j.LastJobRunAt) + " " + j.LastJobStatus)
}

// cronRef is how a command names the job: its label, or its generated
// name when it has none.
func cronRef(j api.CronJob) string {
	if j.Label != "" {
		return j.Label
	}
	return j.Name
}

// cronLabel quotes the label, with the generated name when it differs.
func cronLabel(j api.CronJob) string {
	if j.Label == "" || j.Label == j.Name {
		return strconv.Quote(j.Name)
	}
	if j.Name == "" {
		return strconv.Quote(j.Label)
	}
	return fmt.Sprintf("%q (%s)", j.Label, j.Name)
}

func cronSizeDesc(s api.CronSize) string {
	return fmt.Sprintf("%s (%s CPU, %s RAM)", s.ID, formatCPU(s.CPU), formatMiB(float64(s.RAMMB)))
}

// cronPrice renders a price per minute in cents with the hourly price in
// dollars, e.g. "0.01157¢/min · $0.0069/h".
func cronPrice(centsPerMinute *float64) string {
	if centsPerMinute == nil {
		return priceNotAvailable
	}
	c := *centsPerMinute
	if c == 0 {
		return "free"
	}
	return fmt.Sprintf("%s¢/min · $%.4f/h", strconv.FormatFloat(c, 'g', 4, 64), c*60/100)
}

func formatMaxRun(secs *int) string {
	if secs == nil {
		return "no limit"
	}
	return (time.Duration(*secs) * time.Second).String()
}

func runDuration(r api.CronRun) string {
	if r.DurationSeconds == nil {
		if r.Status == "running" {
			return "running"
		}
		return "-"
	}
	return (time.Duration(*r.DurationSeconds) * time.Second).String()
}

func runReason(r api.CronRun) string {
	reason := r.Reason
	if r.Status == "failed" && r.Message != "" {
		if reason != "" {
			reason += ": "
		}
		reason += truncateRunes(r.Message, 60)
	}
	return dash(reason)
}

// truncateRunes shortens s to at most n runes, ending in "…" when cut.
func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// streamErrorText condenses an error the server relays from Kubernetes,
// which carries the whole client exception (status line, headers, JSON
// body), to the body's message, or else the first line.
func streamErrorText(s string) string {
	if i := strings.Index(s, "HTTP response body:"); i >= 0 {
		var body struct {
			Message string `json:"message"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(s[i+len("HTTP response body:"):])), &body) == nil && body.Message != "" {
			return body.Message
		}
	}
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}
