// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

// Probe timings the cluster uses for a value never set.
const probeDefaultsNote = "Unset timings use a 30s delay, 10s timeout, 30s period and 3 failures."

// scalingDeps are the seams `lyngbak scale` and `lyngbak health-checks` need.
type scalingDeps struct{ appDeps }

type scaleFlags struct {
	replicas       int
	auto           string
	noAuto         bool
	cpu, memory    int
	window         string
	noWindow       bool
	maxBudget      string
	budgetNotify   bool
	noBudgetNotify bool
	stopAtBudget   bool
	noStopAtBudget bool
	worker         string
	yes            bool
}

func newScaleCmd() *cobra.Command {
	return newScaleCmdWith(func(t string) *api.Client { return api.NewClient(t) }, localgit.New(), isTTY)
}

func newScaleCmdWith(newClient clientFactory, git localgit.Git, interactive func(io.Reader) bool) *cobra.Command {
	d := scalingDeps{newAppDeps(newClient, git, interactive)}
	var f scaleFlags
	cmd := withJSON(&cobra.Command{
		Use:   "scale [APP]",
		Short: "Show or change how many replicas an app and its workers run",
		Long: "Without flags, shows the app's scaling: a fixed replica count or the\n" +
			"autoscaling range and thresholds, the daily window, and its workers.\n\n" +
			"  --replicas N            Run a fixed N replicas (turns autoscaling off).\n" +
			"  --auto MIN-MAX          Autoscale between MIN (at least 1) and MAX replicas,\n" +
			"                          on --cpu-threshold PCT and --memory-threshold PCT use\n" +
			"                          (1-100).\n" +
			"  --no-auto               Back to the fixed replica count.\n" +
			"  --window HH:MM-HH:MM    Run the autoscaling maximum inside this daily UTC\n" +
			"                          window; --no-window clears it.\n" +
			"  --max-budget DOLLARS    Monthly budget for the app's own usage (Usage Billing\n" +
			"                          only), in whole dollars; `none` removes it.\n" +
			"  --stop-at-budget        At the budget, scale down to one replica until the\n" +
			"                          next cycle (--no-stop-at-budget turns it off).\n" +
			"  --budget-notify         Email the workspace admins at 50%, 75% and 100% of\n" +
			"                          the budget (--no-budget-notify turns it off).\n" +
			"  --worker NAME           Apply --replicas, --auto, the thresholds and the\n" +
			"                          window to that worker instead; a deploy resets it to\n" +
			"                          app.json's formation.\n\n" +
			"On Usage Billing, letting the app run more replicas costs more: the price\n" +
			"change is shown and confirmed (--yes skips the prompt, required without a\n" +
			"terminal). On a compute, replicas beyond what the compute holds are billed\n" +
			"per use if that is enabled in the dashboard; a note says so. Not available on\n" +
			"free compute.\n\n" + appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.runScale(cmd, f, args)
		},
	})
	addAppTargetFlags(cmd, d.sel)
	fl := cmd.Flags()
	fl.IntVar(&f.replicas, "replicas", 0, "Fixed number of replicas (turns autoscaling off)")
	fl.StringVar(&f.auto, "auto", "", "Autoscale between MIN-MAX replicas, e.g. 1-3")
	fl.BoolVar(&f.noAuto, "no-auto", false, "Turn autoscaling off")
	fl.IntVar(&f.cpu, "cpu-threshold", 0, "CPU use in percent that scales up (1-100)")
	fl.IntVar(&f.memory, "memory-threshold", 0, "Memory use in percent that scales up (1-100)")
	fl.StringVar(&f.window, "window", "", "Daily UTC window HH:MM-HH:MM that runs the autoscaling maximum")
	fl.BoolVar(&f.noWindow, "no-window", false, "Clear the daily window")
	fl.StringVar(&f.maxBudget, "max-budget", "", "Monthly budget in whole US dollars, or none")
	fl.BoolVar(&f.stopAtBudget, "stop-at-budget", false, "Scale down to one replica at the budget")
	fl.BoolVar(&f.noStopAtBudget, "no-stop-at-budget", false, "Keep scaling at the budget")
	fl.BoolVar(&f.budgetNotify, "budget-notify", false, "Email the admins as the budget is used")
	fl.BoolVar(&f.noBudgetNotify, "no-budget-notify", false, "No budget emails")
	fl.StringVar(&f.worker, "worker", "", "Scale this worker instead of the app")
	fl.BoolVarP(&f.yes, "yes", "y", false, "Scale up without asking")
	return cmd
}

// scaleChange is a parsed, validated set of scale flags.
type scaleChange struct {
	u      api.ScalingUpdate
	budget bool // a budget flag is set
}

func (c scaleChange) empty() bool {
	b, _ := c.u.MarshalJSON()
	return string(b) == "{}"
}

func usageErr(format string, a ...any) error {
	return exit.New(exit.CodeUsage, fmt.Sprintf(format, a...))
}

func parseScaleFlags(fs interface{ Changed(string) bool }, f scaleFlags) (scaleChange, error) {
	var c scaleChange
	u := &c.u
	conflict := func(a, b string) error {
		if fs.Changed(a) && fs.Changed(b) {
			return usageErr("--%s and --%s cannot be used together", a, b)
		}
		return nil
	}
	for _, p := range [][2]string{{"replicas", "auto"}, {"auto", "no-auto"}, {"window", "no-window"}, {"stop-at-budget", "no-stop-at-budget"}, {"budget-notify", "no-budget-notify"}} {
		if err := conflict(p[0], p[1]); err != nil {
			return c, err
		}
	}
	if fs.Changed("replicas") {
		if f.replicas < 0 {
			return c, usageErr("invalid --replicas %d; must be 0 or more", f.replicas)
		}
		u.Replicas = &f.replicas
		off := false
		u.AutoScalingEnabled = &off
	}
	if fs.Changed("auto") {
		lo, hi, err := parseRange(f.auto)
		if err != nil {
			return c, err
		}
		on := true
		u.AutoScalingEnabled, u.AutoMinReplicas, u.AutoMaxReplicas = &on, &lo, &hi
	}
	if f.noAuto {
		off := false
		u.AutoScalingEnabled = &off
	}
	for _, t := range []struct {
		name string
		v    int
		dst  **int
	}{{"cpu-threshold", f.cpu, &u.CPUThreshold}, {"memory-threshold", f.memory, &u.MemoryThreshold}} {
		if !fs.Changed(t.name) {
			continue
		}
		if t.v < 1 || t.v > 100 {
			return c, usageErr("invalid --%s %d; must be a percentage from 1 to 100", t.name, t.v)
		}
		v := t.v
		*t.dst = &v
	}
	if fs.Changed("window") {
		a, b, ok := strings.Cut(strings.TrimSpace(f.window), "-")
		sh, sm, okStart := parseClock(strings.TrimSpace(a))
		eh, em, okEnd := parseClock(strings.TrimSpace(b))
		if !ok || !okStart || !okEnd {
			return c, usageErr("invalid --window %q; use HH:MM-HH:MM (24-hour, UTC), e.g. 09:00-17:00", f.window)
		}
		start, end := fmt.Sprintf("%02d:%02d", sh, sm), fmt.Sprintf("%02d:%02d", eh, em)
		on := true
		u.ScalingStartTime, u.ScalingEndTime, u.PeriodEnabled = &start, &end, &on
	}
	if f.noWindow {
		off := false
		u.PeriodEnabled = &off
	}
	if fs.Changed("max-budget") {
		c.budget = true
		s := strings.TrimPrefix(strings.TrimSpace(f.maxBudget), "$")
		switch strings.ToLower(s) {
		case "none", "off":
			u.ClearBudget = true
		default:
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 {
				return c, usageErr("invalid --max-budget %q; a whole number of US dollars (1 or more), or none", f.maxBudget)
			}
			u.MaxMonthlyBudget = &n
		}
	}
	for _, b := range []struct {
		on, off string
		dst     **bool
	}{{"stop-at-budget", "no-stop-at-budget", &u.StopAtBudgetLimitEnabled}, {"budget-notify", "no-budget-notify", &u.BudgetNotificationEnabled}} {
		if fs.Changed(b.on) || fs.Changed(b.off) {
			c.budget = true
			v := fs.Changed(b.on)
			*b.dst = &v
		}
	}
	if f.worker != "" && c.budget {
		return c, usageErr("the budget flags apply to the app, not to a worker; drop --worker")
	}
	return c, nil
}

func parseRange(s string) (int, int, error) {
	a, b, ok := strings.Cut(strings.TrimSpace(s), "-")
	lo, err1 := strconv.Atoi(strings.TrimSpace(a))
	hi, err2 := strconv.Atoi(strings.TrimSpace(b))
	if !ok || err1 != nil || err2 != nil {
		return 0, 0, usageErr("invalid --auto %q; use MIN-MAX, e.g. 1-3", s)
	}
	if lo < 1 {
		return 0, 0, usageErr("invalid --auto %q; the minimum must be at least 1", s)
	}
	if hi < lo {
		return 0, 0, usageErr("invalid --auto %q; the maximum must be at least the minimum", s)
	}
	return lo, hi, nil
}

func (d scalingDeps) runScale(cmd *cobra.Command, f scaleFlags, args []string) error {
	change, err := parseScaleFlags(cmd.Flags(), f)
	if err != nil {
		return err
	}
	if change.empty() && f.worker == "" {
		return d.showScale(cmd, args)
	}
	if jsonOutput(cmd) {
		return usageErr("-o json only shows the scaling; drop it to change the scaling")
	}
	if change.empty() {
		return usageErr("nothing to change for worker %q; pass --replicas, --auto, --no-auto, --cpu-threshold, --memory-threshold, --window or --no-window", f.worker)
	}
	t, err := d.target(cmd, args)
	if err != nil {
		return err
	}
	ctx, client, app := t.ctx, t.client, t.app
	cur, err := client.GetAppScaling(ctx, app.UUID)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	check := "lyngbak scale " + app.Name

	if f.worker != "" {
		w, ok := findWorker(cur.Workers, f.worker)
		if !ok {
			return workerNotFound(app.Name, f.worker, cur.Workers)
		}
		if err := d.confirmScaleUp(cmd, t, cur, w.Quota, fmt.Sprintf("worker %q of app %q", w.Name, app.Name), w.Replicas, workerCeiling(change.u, w.Replicas), f.yes); err != nil {
			return err
		}
		got, err := client.ScaleWorker(ctx, app.UUID, w.Name, change.u)
		if err != nil {
			return maybeDone(err, "scaled", check)
		}
		fmt.Fprintf(out, "Scaled worker %q of app %q:\n", w.Name, app.Name)
		printScaleChanges(out, change.u, nil)
		fmt.Fprintf(out, "It reports %s now. The next deploy resets it to app.json's formation.\n", count(got.Replicas, "replica", "replicas"))
		return nil
	}

	quota := cur.Quota
	if quota == nil {
		quota = &api.Quota{CPUSize: cur.CPUSize, RAMSize: cur.RAMSize * 1024 * 1024}
	}
	before := cur.ScalingProfile
	if err := d.confirmScaleUp(cmd, t, cur, quota, fmt.Sprintf("app %q", app.Name), profileCeiling(before), profileCeiling(applyScaling(before, change.u)), f.yes); err != nil {
		return err
	}
	if err := client.UpdateScalingProfile(ctx, app.UUID, change.u); err != nil {
		return maybeDone(err, "applied", check)
	}
	fmt.Fprintf(out, "Updated the scaling of app %q:\n", app.Name)
	printScaleChanges(out, change.u, &before)
	return nil
}

// confirmScaleUp asks before an app on Usage Billing may run more
// replicas than now; anywhere else, or scaling down, it does nothing.
// Each replica costs what its size costs (GET /workspace/pay_per_use/sizes:
// "what a size costs running all the time, per replica").
func (d scalingDeps) confirmScaleUp(cmd *cobra.Command, t *appTarget, cur *api.AppScaling, quota *api.Quota, what string, from, to int, yes bool) error {
	if to <= from {
		return nil
	}
	if cur.Billing != "pay_per_use" {
		// within_resources is set in the dashboard only and the API does not
		// report it, so the CLI can't tell whether extra replicas are billed.
		if to > 1 && t.app.Compute != nil && t.app.Billing != "workspace_pool" {
			fmt.Fprintln(cmd.ErrOrStderr(), "Note: replicas beyond the compute are billed per use if that is enabled in the dashboard.")
		}
		return nil
	}
	summary := fmt.Sprintf("About to let %s run up to %s (now up to %d) on Usage Billing.\n", what, count(to, "replica", "replicas"), from)
	if size, ok := replicaSize(t, quota); ok && size.MonthlyInCents != nil {
		per := *size.MonthlyInCents
		summary += fmt.Sprintf("Each replica is %s at up to %s/month running all the time: up to %s/month, from up to %s (+%s).",
			size.ID, formatCents(per), formatCents(per*to), formatCents(per*from), formatCents(per*(to-from)))
	} else {
		summary += "Each replica is billed for its CPU and RAM while it runs, so more replicas cost more."
	}
	return confirmSpend(summary, "Scale up?", yes, d.interactive, cmd.InOrStdin(), cmd.ErrOrStderr())
}

// replicaSize finds the Usage Billing size a replica runs at: the quota's
// size code, else the size with its CPU and RAM. A failed lookup only
// loses the price, so the confirmation still runs.
func replicaSize(t *appTarget, quota *api.Quota) (api.UsageSize, bool) {
	if quota == nil {
		return api.UsageSize{}, false
	}
	sizes, err := t.client.ListUsageSizes(t.ctx, "", "app")
	if err != nil {
		return api.UsageSize{}, false
	}
	code := ""
	if quota.SizeCode != nil {
		code = *quota.SizeCode
	}
	ramMB := int(quota.RAMSize/(1024*1024) + 0.5)
	for _, s := range sizes {
		if !s.Free && code != "" && s.ID == code {
			return s, true
		}
	}
	for _, s := range sizes {
		if !s.Free && s.CPU == quota.CPUSize && s.RAMMB == ramMB {
			return s, true
		}
	}
	return api.UsageSize{}, false
}

// profileCeiling is the most replicas a profile lets the app run.
func profileCeiling(p api.ScalingProfile) int {
	if p.AutoScalingEnabled {
		return derefInt(p.AutoMaxReplicas, 1)
	}
	return derefInt(p.Replicas, 1)
}

// workerCeiling is the most replicas the update lets a worker run, or its
// current replicas when the update does not set a count.
func workerCeiling(u api.ScalingUpdate, current int) int {
	switch {
	case u.AutoScalingEnabled != nil && *u.AutoScalingEnabled && u.AutoMaxReplicas != nil:
		return *u.AutoMaxReplicas
	case u.Replicas != nil:
		return *u.Replicas
	}
	return current
}

// applyScaling is the profile after the server applies u.
func applyScaling(p api.ScalingProfile, u api.ScalingUpdate) api.ScalingProfile {
	if u.Replicas != nil {
		p.Replicas = u.Replicas
	}
	if u.AutoScalingEnabled != nil {
		p.AutoScalingEnabled = *u.AutoScalingEnabled
	}
	if u.AutoMinReplicas != nil {
		p.AutoMinReplicas = u.AutoMinReplicas
	}
	if u.AutoMaxReplicas != nil {
		p.AutoMaxReplicas = u.AutoMaxReplicas
	}
	if u.CPUThreshold != nil {
		p.CPUThreshold = u.CPUThreshold
	}
	if u.MemoryThreshold != nil {
		p.MemoryThreshold = u.MemoryThreshold
	}
	if u.PeriodEnabled != nil && !*u.PeriodEnabled {
		p.ScalingStartTime, p.ScalingEndTime = nil, nil
	}
	if u.ScalingStartTime != nil {
		p.ScalingStartTime, p.ScalingEndTime = u.ScalingStartTime, u.ScalingEndTime
	}
	return p
}

func derefInt(p *int, def int) int {
	if p == nil {
		return def
	}
	return *p
}

func scalingMode(p api.ScalingProfile) string {
	if p.AutoScalingEnabled {
		return fmt.Sprintf("autoscaling %d-%d replicas", derefInt(p.AutoMinReplicas, 0), derefInt(p.AutoMaxReplicas, 0))
	}
	return "fixed, " + count(derefInt(p.Replicas, 1), "replica", "replicas")
}

func percent(p *int) string {
	if p == nil {
		return "-"
	}
	return strconv.Itoa(*p) + "%"
}

func scalingWindow(p api.ScalingProfile) string {
	if s, e := deref(p.ScalingStartTime), deref(p.ScalingEndTime); s != "" && e != "" {
		return s + "-" + e + " UTC"
	}
	return "none"
}

// printScaleChanges lists what the update set, with the previous value
// when before is known.
func printScaleChanges(out io.Writer, u api.ScalingUpdate, before *api.ScalingProfile) {
	line := func(label, was, now string) {
		if before != nil && was != now {
			fmt.Fprintf(out, "  %-15s %s (was %s)\n", label+":", now, was)
			return
		}
		fmt.Fprintf(out, "  %-15s %s\n", label+":", now)
	}
	if u.Replicas != nil || u.AutoScalingEnabled != nil || u.AutoMinReplicas != nil || u.AutoMaxReplicas != nil {
		now := ""
		switch {
		case u.AutoScalingEnabled != nil && *u.AutoScalingEnabled:
			now = fmt.Sprintf("autoscaling %d-%d replicas", derefInt(u.AutoMinReplicas, 0), derefInt(u.AutoMaxReplicas, 0))
		case u.Replicas != nil:
			now = "fixed, " + count(*u.Replicas, "replica", "replicas")
		default:
			now = "autoscaling off"
		}
		was := ""
		if before != nil {
			was = scalingMode(*before)
			if u.Replicas == nil && !(u.AutoScalingEnabled != nil && *u.AutoScalingEnabled) {
				now = scalingMode(applyScaling(*before, u))
			}
		}
		line("scaling", was, now)
	}
	if u.CPUThreshold != nil {
		line("cpu threshold", wasOf(before, func(p api.ScalingProfile) string { return percent(p.CPUThreshold) }), percent(u.CPUThreshold))
	}
	if u.MemoryThreshold != nil {
		line("memory threshold", wasOf(before, func(p api.ScalingProfile) string { return percent(p.MemoryThreshold) }), percent(u.MemoryThreshold))
	}
	if u.ScalingStartTime != nil || u.PeriodEnabled != nil {
		now := "none"
		if u.ScalingStartTime != nil {
			now = *u.ScalingStartTime + "-" + *u.ScalingEndTime + " UTC"
		}
		line("window", wasOf(before, scalingWindow), now)
	}
	if u.ClearBudget {
		line("monthly budget", "", "removed")
	} else if u.MaxMonthlyBudget != nil {
		line("monthly budget", "", fmt.Sprintf("$%d", *u.MaxMonthlyBudget))
	}
	if u.StopAtBudgetLimitEnabled != nil {
		line("stop at budget", "", onOff(*u.StopAtBudgetLimitEnabled))
	}
	if u.BudgetNotificationEnabled != nil {
		line("budget emails", "", onOff(*u.BudgetNotificationEnabled))
	}
}

func wasOf(before *api.ScalingProfile, f func(api.ScalingProfile) string) string {
	if before == nil {
		return ""
	}
	return f(*before)
}

func (d scalingDeps) showScale(cmd *cobra.Command, args []string) error {
	t, err := d.target(cmd, args)
	if err != nil {
		return err
	}
	cur, err := t.client.GetAppScaling(t.ctx, t.app.UUID)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, cur)
	}
	out := cmd.OutOrStdout()
	p := cur.ScalingProfile
	fmt.Fprintf(out, "App:        %s\n", t.app.Name)
	fmt.Fprintf(out, "Placement:  %s\n", placement(*t.app))
	fmt.Fprintf(out, "Scaling:    %s\n", scalingMode(p))
	if p.AutoScalingEnabled {
		fmt.Fprintf(out, "Thresholds: CPU %s, memory %s\n", percent(p.CPUThreshold), percent(p.MemoryThreshold))
	}
	fmt.Fprintf(out, "Window:     %s\n", scalingWindow(p))
	if cur.HeldAtMonthlyBudget {
		fmt.Fprintln(out, "Budget:     reached; runs 1 replica until the next billing cycle or a higher budget")
	}
	fmt.Fprintln(out)
	if len(cur.Workers) == 0 {
		fmt.Fprintln(out, "No workers.")
		return nil
	}
	fmt.Fprintln(out, "Workers:")
	tbl := output.NewTable([]string{"name", "state", "replicas", "size"})
	for _, w := range cur.Workers {
		tbl.Row(w.Name, dash(w.State), strconv.Itoa(w.Replicas), quotaSize(w.Quota))
	}
	return tbl.Render(out)
}

func quotaSize(q *api.Quota) string {
	if q == nil {
		return "-"
	}
	if q.SizeCode != nil && *q.SizeCode != "" {
		return *q.SizeCode
	}
	if q.CPUSize <= 0 || q.RAMSize <= 0 {
		return "-"
	}
	return formatCPU(q.CPUSize) + "c/" + formatMiB(q.RAMSize/(1024*1024))
}

func findWorker(ws []api.Worker, name string) (api.Worker, bool) {
	for _, w := range ws {
		if strings.EqualFold(w.Name, strings.TrimSpace(name)) {
			return w, true
		}
	}
	return api.Worker{}, false
}

func workerNotFound(app, name string, ws []api.Worker) error {
	if len(ws) == 0 {
		return exit.New(exit.CodeNotFound, fmt.Sprintf("app %q has no workers", app))
	}
	names := make([]string, len(ws))
	for i, w := range ws {
		names[i] = w.Name
	}
	return exit.New(exit.CodeNotFound, fmt.Sprintf("app %q has no worker %q; its workers: %s", app, name, strings.Join(names, ", ")))
}

var probeNames = []string{"liveness", "readiness", "startup"}

// probeFlags are the set flags of one probe.
type probeFlags struct {
	state                             string // PATH, on or off
	delay, timeout, period, failures  int
	notify                            string
	stateSet, delaySet, timeoutSet    bool
	periodSet, failuresSet, notifySet bool
}

func newHealthChecksCmd() *cobra.Command {
	return newHealthChecksCmdWith(func(t string) *api.Client { return api.NewClient(t) }, localgit.New(), isTTY)
}

func newHealthChecksCmdWith(newClient clientFactory, git localgit.Git, interactive func(io.Reader) bool) *cobra.Command {
	d := scalingDeps{newAppDeps(newClient, git, interactive)}
	cmd := withJSON(&cobra.Command{
		Use:     "health-checks [APP]",
		Aliases: []string{"healthchecks"},
		Short:   "Show and change an app's liveness, readiness and startup probes",
		Long: "Without a subcommand, lists the app's health checks: liveness (restarts an\n" +
			"unhealthy replica), readiness (takes it out of traffic until ready) and\n" +
			"startup (holds the other probes until the app has started).\n\n" + appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.listHealthChecks(cmd, args)
		},
	})
	addAppTargetFlags(cmd, d.sel)
	list := withJSON(&cobra.Command{
		Use:           "list [APP]",
		Aliases:       []string{"ls"},
		Short:         "List an app's health checks",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.listHealthChecks(cmd, args)
		},
	})
	cmd.AddCommand(list, d.newHealthChecksSetCmd())
	return cmd
}

func (d scalingDeps) newHealthChecksSetCmd() *cobra.Command {
	flags := map[string]*probeFlags{}
	cmd := &cobra.Command{
		Use:   "set [APP]",
		Short: "Change an app's health checks",
		Long: "Change only the settings given; for each probe (liveness, readiness, startup):\n\n" +
			"  --liveness PATH|on|off     Probe this HTTP path (starts with /), turn the probe\n" +
			"                             on with its stored path, or turn it off.\n" +
			"  --liveness-delay S         Seconds before the first probe (0 or more).\n" +
			"  --liveness-timeout S       Seconds before a probe times out (1 or more).\n" +
			"  --liveness-period S        Seconds between probes (1 or more).\n" +
			"  --liveness-failures N      Failures in a row that count as failed (1 or more).\n" +
			"  --liveness-notify LIST     in-app, email, in-app,email, or none.\n\n" +
			"Probe changes roll out new replicas of the app (a rolling restart); changing\n" +
			"only notifications does not. " + probeDefaultsNote + "\n\n" + appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			fs := cmd.Flags()
			for _, n := range probeNames {
				p := flags[n]
				p.stateSet, p.delaySet, p.timeoutSet = fs.Changed(n), fs.Changed(n+"-delay"), fs.Changed(n+"-timeout")
				p.periodSet, p.failuresSet, p.notifySet = fs.Changed(n+"-period"), fs.Changed(n+"-failures"), fs.Changed(n+"-notify")
			}
			return d.runHealthChecksSet(cmd, flags, args)
		},
	}
	fl := cmd.Flags()
	for _, n := range probeNames {
		p := &probeFlags{}
		flags[n] = p
		fl.StringVar(&p.state, n, "", "HTTP path of the "+n+" probe, on, or off")
		fl.IntVar(&p.delay, n+"-delay", 0, "Seconds before the first "+n+" probe")
		fl.IntVar(&p.timeout, n+"-timeout", 0, "Seconds before a "+n+" probe times out")
		fl.IntVar(&p.period, n+"-period", 0, "Seconds between "+n+" probes")
		fl.IntVar(&p.failures, n+"-failures", 0, "Failures in a row before the "+n+" probe fails")
		fl.StringVar(&p.notify, n+"-notify", "", "Notify on "+n+" failures: in-app, email, both (comma-separated) or none")
	}
	return cmd
}

// probeUpdate holds the pointers of one probe's fields in the request.
type probeUpdate struct {
	enabled                          **bool
	path                             **string
	delay, timeout, period, failures **int
	inApp, email                     **bool
}

func probeFields(u *api.HealthChecksUpdate, name string) probeUpdate {
	switch name {
	case "liveness":
		return probeUpdate{&u.LivenessProbeEnabled, &u.LivenessProbePath, &u.LivenessProbeInitialDelaySeconds, &u.LivenessProbeTimeoutSeconds,
			&u.LivenessProbePeriodSeconds, &u.LivenessProbeFailureThreshold, &u.LivenessInAppFailureNotificationEnabled, &u.LivenessEmailFailureNotificationEnabled}
	case "readiness":
		return probeUpdate{&u.ReadinessProbeEnabled, &u.ReadinessProbePath, &u.ReadinessProbeInitialDelaySeconds, &u.ReadinessProbeTimeoutSeconds,
			&u.ReadinessProbePeriodSeconds, &u.ReadinessProbeFailureThreshold, &u.ReadinessInAppFailureNotificationEnabled, &u.ReadinessEmailFailureNotificationEnabled}
	default:
		return probeUpdate{&u.StartupProbeEnabled, &u.StartupProbePath, &u.StartupProbeInitialDelaySeconds, &u.StartupProbeTimeoutSeconds,
			&u.StartupProbePeriodSeconds, &u.StartupProbeFailureThreshold, &u.StartupInAppFailureNotificationEnabled, &u.StartupEmailFailureNotificationEnabled}
	}
}

// parseHealthChecks validates the flags and builds the request and the
// lines describing it. restarts reports a change to a probe itself, which
// the server sends to the cluster as a new pod template.
func parseHealthChecks(flags map[string]*probeFlags) (u api.HealthChecksUpdate, lines []string, restarts bool, err error) {
	for _, n := range probeNames {
		p := flags[n]
		f := probeFields(&u, n)
		if p.stateSet {
			s := strings.TrimSpace(p.state)
			switch strings.ToLower(s) {
			case "off":
				v := false
				*f.enabled = &v
				lines = append(lines, n+": off")
			case "on":
				v := true
				*f.enabled = &v
				lines = append(lines, n+": on")
			default:
				if !strings.HasPrefix(s, "/") || strings.ContainsAny(s, " \t") {
					return u, nil, false, usageErr("invalid --%s %q; an HTTP path starting with /, on, or off", n, p.state)
				}
				v := true
				*f.enabled, *f.path = &v, &s
				lines = append(lines, n+": on, path "+s)
			}
			restarts = true
		}
		for _, t := range []struct {
			set      bool
			flag     string
			v, min   int
			dst      **int
			label    string
			suffix   string
			minLabel string
		}{
			{p.delaySet, "delay", p.delay, 0, f.delay, "delay", "s", "0"},
			{p.timeoutSet, "timeout", p.timeout, 1, f.timeout, "timeout", "s", "1"},
			{p.periodSet, "period", p.period, 1, f.period, "period", "s", "1"},
			{p.failuresSet, "failures", p.failures, 1, f.failures, "failures", "", "1"},
		} {
			if !t.set {
				continue
			}
			if t.v < t.min {
				return u, nil, false, usageErr("invalid --%s-%s %d; must be %s or more", n, t.flag, t.v, t.minLabel)
			}
			v := t.v
			*t.dst = &v
			lines = append(lines, fmt.Sprintf("%s %s: %d%s", n, t.label, v, t.suffix))
			restarts = true
		}
		if p.notifySet {
			inApp, email, err := parseNotify(n, p.notify)
			if err != nil {
				return u, nil, false, err
			}
			*f.inApp, *f.email = &inApp, &email
			lines = append(lines, n+" notify: "+notifyLabel(inApp, email))
		}
	}
	if len(lines) == 0 {
		return u, nil, false, usageErr("nothing to change; pass a probe flag such as --readiness /health; see: lyngbak health-checks set --help")
	}
	return u, lines, restarts, nil
}

func parseNotify(probe, s string) (inApp, email bool, err error) {
	v := strings.ToLower(strings.TrimSpace(s))
	if v == "none" || v == "off" {
		return false, false, nil
	}
	for _, part := range strings.Split(v, ",") {
		switch strings.TrimSpace(part) {
		case "in-app", "inapp", "app":
			inApp = true
		case "email":
			email = true
		default:
			return false, false, usageErr("invalid --%s-notify %q; in-app, email, in-app,email, or none", probe, s)
		}
	}
	return inApp, email, nil
}

func notifyLabel(inApp, email bool) string {
	switch {
	case inApp && email:
		return "in-app, email"
	case inApp:
		return "in-app"
	case email:
		return "email"
	}
	return "none"
}

func (d scalingDeps) runHealthChecksSet(cmd *cobra.Command, flags map[string]*probeFlags, args []string) error {
	u, lines, restarts, err := parseHealthChecks(flags)
	if err != nil {
		return err
	}
	t, err := d.target(cmd, args)
	if err != nil {
		return err
	}
	if err := t.client.UpdateHealthChecks(t.ctx, t.app.UUID, u); err != nil {
		return maybeDone(err, "applied", "lyngbak health-checks "+t.app.Name)
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Updated the health checks of app %q:\n", t.app.Name)
	for _, l := range lines {
		fmt.Fprintf(out, "  %s\n", l)
	}
	if restarts {
		fmt.Fprintln(out, "The probe change rolls out new replicas of the app (a rolling restart); an app not deployed yet gets it on its first deploy.")
	} else {
		fmt.Fprintln(out, "Notification changes take effect without a restart.")
	}
	return nil
}

func (d scalingDeps) listHealthChecks(cmd *cobra.Command, args []string) error {
	t, err := d.target(cmd, args)
	if err != nil {
		return err
	}
	cur, err := t.client.GetAppScaling(t.ctx, t.app.UUID)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, cur.HealthChecks)
	}
	hc := cur.HealthChecks
	type row struct {
		name                             string
		enabled                          bool
		path                             *string
		delay, timeout, period, failures api.FlexInt
		inApp, email                     bool
	}
	rows := []row{
		{"liveness", hc.LivenessProbeEnabled, hc.LivenessProbePath, hc.LivenessProbeInitialDelaySeconds, hc.LivenessProbeTimeoutSeconds,
			hc.LivenessProbePeriodSeconds, hc.LivenessProbeFailureThreshold, hc.LivenessInAppFailureNotificationEnabled, hc.LivenessEmailFailureNotificationEnabled},
		{"readiness", hc.ReadinessProbeEnabled, hc.ReadinessProbePath, hc.ReadinessProbeInitialDelaySeconds, hc.ReadinessProbeTimeoutSeconds,
			hc.ReadinessProbePeriodSeconds, hc.ReadinessProbeFailureThreshold, hc.ReadinessInAppFailureNotificationEnabled, hc.ReadinessEmailFailureNotificationEnabled},
		{"startup", hc.StartupProbeEnabled, hc.StartupProbePath, hc.StartupProbeInitialDelaySeconds, hc.StartupProbeTimeoutSeconds,
			hc.StartupProbePeriodSeconds, hc.StartupProbeFailureThreshold, hc.StartupInAppFailureNotificationEnabled, hc.StartupEmailFailureNotificationEnabled},
	}
	out := cmd.OutOrStdout()
	tbl := output.NewTable([]string{"probe", "enabled", "path", "delay", "timeout", "period", "failures", "notify"})
	for _, r := range rows {
		tbl.Row(r.name, onOff(r.enabled), dash(deref(r.path)), seconds(r.delay, "s"), seconds(r.timeout, "s"), seconds(r.period, "s"), seconds(r.failures, ""), notifyLabel(r.inApp, r.email))
	}
	if err := tbl.Render(out); err != nil {
		return err
	}
	fmt.Fprintln(out, probeDefaultsNote)
	return nil
}

func seconds(v api.FlexInt, suffix string) string {
	if !v.Valid {
		return "-"
	}
	return strconv.Itoa(v.Value) + suffix
}
