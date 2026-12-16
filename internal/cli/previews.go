// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/ui"
)

const previewIDHelp = "ID is the preview environment's number, as shown by `lyngbak previews`, or the\n" +
	"name of its preview app."

// previewsDeps are the seams `lyngbak previews` needs.
type previewsDeps struct{ appDeps }

func newPreviewsCmd() *cobra.Command {
	return newPreviewsCmdWith(func(t string) *api.Client { return api.NewClient(t) }, localgit.New(), isTTY)
}

func newPreviewsCmdWith(newClient clientFactory, git localgit.Git, interactive func(io.Reader) bool) *cobra.Command {
	d := previewsDeps{newAppDeps(newClient, git, interactive)}
	var status string
	cmd := withJSON(&cobra.Command{
		Use:     "previews [APP]",
		Aliases: []string{"preview"},
		Short:   "Configure an app's preview environments and list, redeploy or delete them",
		Long: "Preview environments are copies of an app that Lyngbak creates from GitHub pull\n" +
			"requests or pushed branches. Set when they are created, where they run and\n" +
			"when they are cleaned up with `lyngbak previews config set`; list, inspect,\n" +
			"redeploy and delete them here. Without a subcommand, lists the app's preview\n" +
			"environments.\n\n" + previewIDHelp + "\n\n" + appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd, args, status)
		},
	})
	addAppTargetFlags(cmd, d.sel)
	bindPreviewStatus(cmd, &status)
	cmd.AddCommand(d.newListCmd(), d.newGetCmd(), d.newRedeployCmd(), d.newDeleteCmd(), d.newConfigCmd())
	return cmd
}

func bindPreviewStatus(cmd *cobra.Command, status *string) {
	cmd.Flags().StringVar(status, "status", "", "Only preview environments in this state: "+strings.Join(api.PreviewStatuses, ", "))
}

func (d previewsDeps) newListCmd() *cobra.Command {
	var status string
	cmd := withJSON(&cobra.Command{
		Use:     "list [APP]",
		Aliases: []string{"ls"},
		Short:   "List an app's preview environments, newest first",
		Long: "List the preview environments of a Lyngbak app, newest first: ID, preview app,\n" +
			"pull request or branch, state, URL and when it was created.\n\n" + appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd, args, status)
		},
	})
	bindPreviewStatus(cmd, &status)
	return cmd
}

func (d previewsDeps) newGetCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "get ID [APP]",
		Short:         "Show one preview environment",
		Long:          "Show a preview environment: its preview app and URL, pull request, branch,\ncommit, last error and timestamps.\n\n" + previewIDHelp + "\n\n" + appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, p, err := d.targetPreview(cmd, args)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, p)
			}
			printPreview(cmd.OutOrStdout(), t.app, p)
			return nil
		},
	})
}

func (d previewsDeps) newRedeployCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "redeploy ID [APP]",
		Short: "Redeploy a preview environment at the commit it tracks",
		Long: "Deploy a preview environment again at the commit it already tracks, e.g. to\n" +
			"retry a failed one. New commits deploy on their own while auto-deploy is on.\n" +
			"The API token needs the apps:deploy permission.\n\n" + previewIDHelp + "\n\n" + appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, p, err := d.targetPreview(cmd, args)
			if err != nil {
				return err
			}
			msg, err := t.client.RedeployPreview(t.ctx, t.app.UUID, p.ID)
			if err != nil {
				return deployActionError(err, "redeploy preview environments", "started", fmt.Sprintf("lyngbak previews get %d %s", p.ID, t.app.Name))
			}
			line := fmt.Sprintf("Redeploying preview environment %d of %q", p.ID, t.app.Name)
			if sha := shortSHA(deref(p.CommitSHA)); sha != "" {
				line += " at commit " + sha
			}
			fmt.Fprintln(cmd.OutOrStdout(), line+".")
			printServerMessage(msg, cmd.ErrOrStderr())
			return nil
		},
	}
}

func (d previewsDeps) newDeleteCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete ID [APP]",
		Aliases: []string{"rm", "remove"},
		Short:   "Delete a preview environment and its preview app",
		Long: "Delete a preview environment. Its preview app is deleted with everything it\n" +
			"holds, including its add-ons and their data; this cannot be undone. The\n" +
			"teardown runs in the background and the preview is listed as destroying until\n" +
			"it finishes.\n\n" +
			"You type the preview app's name to confirm; --yes skips the prompt (required\n" +
			"without a terminal). The API token needs the apps:manage permission.\n\n" +
			previewIDHelp + "\n\n" + appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.delete(cmd, args, yes)
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Delete without asking")
	return cmd
}

func (d previewsDeps) list(cmd *cobra.Command, args []string, status string) error {
	status = strings.TrimSpace(status)
	if status != "" && !slices.Contains(api.PreviewStatuses, status) {
		return usageErr("invalid --status %s; use one of: %s", status, strings.Join(api.PreviewStatuses, ", "))
	}
	t, err := d.target(cmd, args)
	if err != nil {
		return err
	}
	ps, err := t.client.ListPreviews(t.ctx, t.app.UUID, status)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, ps)
	}
	out := cmd.OutOrStdout()
	if len(ps) == 0 {
		if status != "" {
			fmt.Fprintf(out, "No preview environments of %q are %s.\n", t.app.Name, status)
		} else {
			fmt.Fprintf(out, "App %q has no preview environments; they are created from GitHub pull requests or branches once turned on with: lyngbak previews config set %s --enabled\n", t.app.Name, t.app.Name)
		}
		return nil
	}
	tbl := output.NewTable([]string{"id", "name", "source", "state", "url", "created"})
	for _, p := range ps {
		tbl.Row(strconv.Itoa(p.ID), dash(deref(p.AppName)), previewSource(p), p.Status, dash(deref(p.URL)), formatTimestamp(p.CreatedAt))
	}
	return tbl.Render(out)
}

func (d previewsDeps) delete(cmd *cobra.Command, args []string, yes bool) error {
	t, p, err := d.targetPreview(cmd, args)
	if err != nil {
		return err
	}
	a := destructive{
		verb: "delete", what: fmt.Sprintf("preview environment %d", p.ID), prep: "of", target: fmt.Sprintf("app %q", t.app.Name),
		items: previewSummary(p),
	}
	name := deref(p.AppName)
	if name == "" {
		err = confirmDestructive(cmd, t.client, d.interactive, yes, a)
	} else {
		a.items = append(a.items, "its preview app "+name+" is deleted with its add-ons and their data; this cannot be undone")
		printDestructive(cmd, t.client, a)
		err = confirmTypedName(cmd.InOrStdin(), cmd.ErrOrStderr(), d.interactive, yes, "preview app", name)
	}
	if err != nil {
		return err
	}
	msg, err := t.client.DeletePreview(t.ctx, t.app.UUID, p.ID)
	if err != nil {
		if exitCodeOf(err) == exit.CodePermissionDenied {
			return exit.New(exit.CodePermissionDenied, "the token cannot delete preview environments; it needs the apps:manage permission ("+err.Error()+")")
		}
		return maybeDone(err, "deleted", "lyngbak previews "+t.app.Name)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Deleting preview environment %d of %q; it is listed as destroying until the teardown finishes.\n", p.ID, t.app.Name)
	printServerMessage(msg, cmd.ErrOrStderr())
	return nil
}

// targetPreview resolves the app (args[1], optional) and the preview
// environment args[0] names.
func (d previewsDeps) targetPreview(cmd *cobra.Command, args []string) (*appTarget, *api.Preview, error) {
	ident := strings.TrimSpace(args[0])
	if ident == "" {
		return nil, nil, usageErr("give the preview environment's ID")
	}
	t, err := d.target(cmd, args[1:])
	if err != nil {
		return nil, nil, err
	}
	p, err := findPreview(t.ctx, t.client, t.app, ident)
	if err != nil {
		return nil, nil, err
	}
	return t, p, nil
}

// findPreview returns the preview environment ident names: its numeric ID,
// fetched directly, or its preview app's name, matched in the list.
func findPreview(ctx context.Context, client *api.Client, app *api.App, ident string) (*api.Preview, error) {
	if id, err := strconv.Atoi(ident); err == nil && id > 0 {
		p, err := client.GetPreview(ctx, app.UUID, id)
		if api.StatusCode(err) == 404 {
			return nil, exit.New(exit.CodeNotFound, fmt.Sprintf("app %q has no preview environment %d; list them with: lyngbak previews %s", app.Name, id, app.Name))
		}
		return p, err
	}
	ps, err := client.ListPreviews(ctx, app.UUID, "")
	if err != nil {
		return nil, err
	}
	for i := range ps {
		if strings.EqualFold(deref(ps[i].AppName), ident) {
			return &ps[i], nil
		}
	}
	return nil, exit.New(exit.CodeNotFound, fmt.Sprintf("app %q has no preview environment %q; give its ID or preview app name, as listed by: lyngbak previews %s", app.Name, ident, app.Name))
}

// previewSource is the pull request and branch a preview was created from.
func previewSource(p api.Preview) string {
	branch := deref(p.Branch)
	if p.PullRequestNumber != nil {
		if branch == "" {
			return fmt.Sprintf("PR #%d", *p.PullRequestNumber)
		}
		return fmt.Sprintf("PR #%d %s", *p.PullRequestNumber, branch)
	}
	return dash(branch)
}

// previewSummary is the confirmation detail of a preview environment.
func previewSummary(p *api.Preview) []string {
	lines := []string{"State:     " + p.Status, "Source:    " + previewSource(*p)}
	if u := deref(p.URL); u != "" {
		lines = append(lines, "URL:       "+u)
	}
	return lines
}

func printPreview(w io.Writer, app *api.App, p *api.Preview) {
	fmt.Fprintf(w, "ID:            %d\n", p.ID)
	fmt.Fprintf(w, "App:           %s\n", app.Name)
	fmt.Fprintf(w, "State:         %s\n", p.Status)
	fmt.Fprintf(w, "Preview app:   %s\n", dash(deref(p.AppName)))
	fmt.Fprintf(w, "URL:           %s\n", dash(deref(p.URL)))
	if p.PullRequestNumber != nil {
		pr := fmt.Sprintf("#%d", *p.PullRequestNumber)
		if title := deref(p.PullRequestTitle); title != "" {
			pr += " " + title
		}
		if author := deref(p.PullRequestAuthor); author != "" {
			pr += " by " + author
		}
		state := deref(p.PullRequestState)
		if p.PullRequestMerged != nil && *p.PullRequestMerged {
			state = "merged"
		}
		if state != "" {
			pr += " (" + state + ")"
		}
		fmt.Fprintf(w, "Pull request:  %s\n", pr)
		if u := deref(p.PullRequestURL); u != "" {
			fmt.Fprintf(w, "               %s\n", u)
		}
	}
	branch := dash(deref(p.Branch))
	if base := deref(p.BaseBranch); base != "" {
		branch += " → " + base
	}
	fmt.Fprintf(w, "Branch:        %s\n", branch)
	fmt.Fprintf(w, "Commit:        %s\n", dash(deref(p.CommitSHA)))
	if e := strings.TrimSpace(deref(p.DeploymentError)); e != "" {
		fmt.Fprintf(w, "Error:         %s\n", e)
	}
	fmt.Fprintf(w, "Last commit:   %s\n", formatTimestamp(deref(p.LastCommitAt)))
	fmt.Fprintf(w, "Last deployed: %s\n", formatTimestamp(deref(p.LastDeployedAt)))
	if c := deref(p.ClosedAt); c != "" {
		fmt.Fprintf(w, "Closed:        %s\n", formatTimestamp(c))
	}
	fmt.Fprintf(w, "Expires:       %s\n", formatTimestamp(deref(p.ExpiresAt)))
	fmt.Fprintf(w, "Created:       %s\n", formatTimestamp(p.CreatedAt))
}

func (d previewsDeps) newConfigCmd() *cobra.Command {
	cmd := withJSON(&cobra.Command{
		Use:   "config [APP]",
		Short: "Show an app's preview environment config",
		Long: "Show when preview environments are created for an app, where they run, what\n" +
			"they clone and when they are cleaned up, or that they were never configured.\n\n" + appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := d.target(cmd, args)
			if err != nil {
				return err
			}
			cfg, configured, err := t.client.GetPreviewConfig(t.ctx, t.app.UUID)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				if !configured {
					return printJSON(cmd, nil)
				}
				return printJSON(cmd, cfg)
			}
			out := cmd.OutOrStdout()
			if !configured {
				fmt.Fprintf(out, "Preview environments of %q are not configured; turn them on with: lyngbak previews config set %s --enabled\n", t.app.Name, t.app.Name)
				return nil
			}
			fmt.Fprintf(out, "Preview environments of %q:\n", t.app.Name)
			for _, l := range previewConfigLines(cfg, t.app, previewNames(t, cfg)) {
				fmt.Fprintf(out, "  %-15s %s\n", l.label+":", l.value)
			}
			if !cfg.Enabled {
				fmt.Fprintf(cmd.ErrOrStderr(), "Turn them on with: lyngbak previews config set %s --enabled\n", t.app.Name)
			}
			return nil
		},
	})
	cmd.AddCommand(d.newConfigSetCmd())
	return cmd
}

// previewSetFlags are the flags of `previews config set`.
type previewSetFlags struct {
	enabled, disabled                          bool
	resource, compute, targetProject           string
	trigger, filter, filterValue               string
	autoDeploy                                 bool
	cleanupMerge, cleanupClose, cleanupBranch  bool
	cleanupInactive                            bool
	inactivityDays, retentionDays              int
	retentionFrom                              string
	comment                                    bool
	cloneVars, cloneSecretFiles, cloneSecurity bool
	tier, size                                 string
	yes                                        bool
}

// Flag values mapped to the API's.
var (
	previewResourceFlag = map[string]string{"parent": "parent", "existing": "existing", "usage": "pay_per_use", "pool": "workspace_pool"}
	previewTriggerFlag  = map[string]string{"pull-request": "pull_request", "every-branch": "every_branch"}
	previewFilterFlag   = map[string]string{"auto": "auto", "label": "label", "branch": "branch_pattern", "pr-name": "pr_name_pattern"}
	previewRetainFlag   = map[string]string{"pr-close": "after_pr_close", "creation": "from_creation"}
)

func (d previewsDeps) newConfigSetCmd() *cobra.Command {
	var f previewSetFlags
	cmd := &cobra.Command{
		Use:   "set [APP] [flags]",
		Short: "Change an app's preview environment config",
		Long: "Create or change the preview environment config of an app. Only the flags\n" +
			"given change; the output lists what changed. A first config starts from the\n" +
			"server's defaults (off, where the app runs, every pull request, auto-deploy,\n" +
			"clean up on merge, kept 7 days after the pull request closes).\n\n" +
			"Where previews run (--resource):\n" +
			"  parent     where the app runs: on its compute, or on Usage Billing like it\n" +
			"  existing   on the compute named by --compute\n" +
			"  usage      on Usage Billing, without a compute, in the app's region\n" +
			"  pool       in the workspace pool (enterprise contracts), without a compute\n" +
			"An app on Usage Billing takes only parent. Previews without a compute run at\n" +
			"--tier and --size (the app's until set) and each one is billed for its CPU and\n" +
			"RAM while it exists; turning that on, or a different size, shows the price\n" +
			"and asks (--yes skips the prompt; required without a terminal). Previews on\n" +
			"a compute use its capacity and add nothing to the bill.\n\n" +
			"When previews are created (--trigger, --filter):\n" +
			"  pull-request   one per pull request (drafts are skipped), narrowed by\n" +
			"                 --filter auto (all), label, branch or pr-name, with the label\n" +
			"                 or glob pattern in --filter-value (e.g. \"feature/*\", \"feat:*\")\n" +
			"  every-branch   one per pushed branch other than main/master; only --filter\n" +
			"                 auto or branch apply, and no GitHub comment is posted\n\n" +
			"Boolean flags take =false to turn a setting off, e.g. --auto-deploy=false.\n" +
			"Preview environments are only created for apps deployed from GitHub.\n\n" + appTargetHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.configSet(cmd, args, f)
		},
	}
	fl := cmd.Flags()
	fl.BoolVar(&f.enabled, "enabled", false, "Turn preview environments on")
	fl.BoolVar(&f.disabled, "disabled", false, "Turn preview environments off")
	fl.StringVar(&f.resource, "resource", "", "Where previews run: parent, existing, usage or pool")
	fl.StringVar(&f.compute, "compute", "", "Compute (name or UUID) previews run on; implies --resource existing")
	fl.StringVar(&f.targetProject, "target-project", "", "Project (name or UUID) previews land in, or parent for the app's project")
	fl.StringVar(&f.trigger, "trigger", "", "What creates a preview: pull-request or every-branch")
	fl.StringVar(&f.filter, "filter", "", "Which pull requests or branches qualify: auto, label, branch or pr-name")
	fl.StringVar(&f.filterValue, "filter-value", "", "The label (--filter label) or glob pattern (--filter branch|pr-name)")
	fl.BoolVar(&f.autoDeploy, "auto-deploy", false, "Redeploy a preview on every push to its branch")
	fl.BoolVar(&f.cleanupMerge, "cleanup-on-merge", false, "Delete a preview when its pull request is merged")
	fl.BoolVar(&f.cleanupClose, "cleanup-on-close", false, "Delete a preview when its pull request is closed unmerged")
	fl.BoolVar(&f.cleanupBranch, "cleanup-on-branch-delete", false, "Delete a preview when its branch is deleted")
	fl.BoolVar(&f.cleanupInactive, "cleanup-on-inactivity", false, "Delete a preview after --inactivity-days without a commit")
	fl.IntVar(&f.inactivityDays, "inactivity-days", 0, "Days without a commit before an inactive preview is deleted")
	fl.IntVar(&f.retentionDays, "retention-days", 0, "Days a preview is kept before it expires")
	fl.StringVar(&f.retentionFrom, "retention-from", "", "Count --retention-days from: pr-close or creation")
	fl.BoolVar(&f.comment, "comment", false, "Post the preview URL as a pull request comment")
	fl.BoolVar(&f.cloneVars, "clone-vars", false, "Copy the app's variables into previews")
	fl.BoolVar(&f.cloneSecretFiles, "clone-secret-files", false, "Copy the app's secret files into previews")
	fl.BoolVar(&f.cloneSecurity, "clone-security", false, "Copy the app's security settings into previews")
	fl.StringVar(&f.tier, "tier", "", "CPU class of previews without a compute: hobby (shared) or pro (dedicated)")
	fl.StringVar(&f.size, "size", "", "Size code of previews without a compute (see: lyngbak sizes), or app for the app's size")
	fl.BoolVarP(&f.yes, "yes", "y", false, "Accept a Usage Billing price without asking")
	return cmd
}

// previewChange is a validated `config set`: the request body and what
// the flags asked for, read against the current config.
type previewChange struct {
	u api.PreviewConfigUpdate
	// sizeSet is true when --tier or --size was given.
	sizeSet bool
}

// parsePreviewFlags checks the flags that need no server state and maps
// them to the request; anything invalid exits 2 before a request.
func parsePreviewFlags(fs interface{ Changed(string) bool }, f previewSetFlags) (previewChange, error) {
	var c previewChange
	u := &c.u
	given := false
	changed := func(name string) bool {
		if fs.Changed(name) {
			given = true
			return true
		}
		return false
	}
	pick := func(name, val string, m map[string]string) (string, error) {
		v := strings.TrimSpace(strings.ToLower(val))
		if apiVal, ok := m[v]; ok {
			return apiVal, nil
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		return "", usageErr("invalid --%s %q; use one of: %s", name, val, strings.Join(keys, ", "))
	}
	boolFlag := func(name string, v bool) *bool {
		if changed(name) {
			return &v
		}
		return nil
	}
	var err error

	if fs.Changed("enabled") && fs.Changed("disabled") {
		return c, usageErr("--enabled and --disabled cannot be used together")
	}
	if changed("enabled") {
		u.Enabled = &f.enabled
	}
	if changed("disabled") {
		off := !f.disabled
		u.Enabled = &off
	}
	if changed("resource") {
		if u.ResourceMode, err = pick("resource", f.resource, previewResourceFlag); err != nil {
			return c, err
		}
	}
	if changed("compute") {
		if strings.TrimSpace(f.compute) == "" {
			return c, usageErr("--compute needs a compute name or UUID")
		}
		if u.ResourceMode != "" && u.ResourceMode != "existing" {
			return c, usageErr("--compute only applies to --resource existing")
		}
		u.ResourceMode = "existing"
	}
	if changed("target-project") && strings.TrimSpace(f.targetProject) == "" {
		return c, usageErr("--target-project needs a project name or UUID, or parent")
	}
	if changed("trigger") {
		if u.TriggerMode, err = pick("trigger", f.trigger, previewTriggerFlag); err != nil {
			return c, err
		}
	}
	if changed("filter") {
		if u.TriggerFilter, err = pick("filter", f.filter, previewFilterFlag); err != nil {
			return c, err
		}
	}
	if changed("filter-value") && strings.TrimSpace(f.filterValue) == "" {
		return c, usageErr("--filter-value cannot be empty")
	}
	u.AutoDeployOnPush = boolFlag("auto-deploy", f.autoDeploy)
	u.CleanupOnPRMerge = boolFlag("cleanup-on-merge", f.cleanupMerge)
	u.CleanupOnPRClose = boolFlag("cleanup-on-close", f.cleanupClose)
	u.CleanupOnBranchDelete = boolFlag("cleanup-on-branch-delete", f.cleanupBranch)
	u.CleanupOnInactivity = boolFlag("cleanup-on-inactivity", f.cleanupInactive)
	u.CommentOnGitHub = boolFlag("comment", f.comment)
	for _, n := range []struct {
		name string
		v    int
		dst  **int
	}{{"inactivity-days", f.inactivityDays, &u.InactivityDays}, {"retention-days", f.retentionDays, &u.RetentionDays}} {
		if changed(n.name) {
			if n.v < 1 {
				return c, usageErr("--%s must be at least 1", n.name)
			}
			v := n.v
			*n.dst = &v
		}
	}
	if changed("retention-from") {
		if u.RetentionMode, err = pick("retention-from", f.retentionFrom, previewRetainFlag); err != nil {
			return c, err
		}
	}
	for _, name := range []string{"clone-vars", "clone-secret-files", "clone-security"} {
		changed(name)
	}
	if changed("tier") {
		u.Tier = strings.ToLower(strings.TrimSpace(f.tier))
		if !slices.Contains(api.PreviewTiers, u.Tier) {
			return c, usageErr("invalid --tier %q; use hobby or pro", f.tier)
		}
		c.sizeSet = true
	}
	if changed("size") {
		s := strings.TrimSpace(f.size)
		if s == "" {
			return c, usageErr("--size needs a size code (see: lyngbak sizes), or app for the app's size")
		}
		if strings.EqualFold(s, "app") {
			s = ""
		}
		u.Size = &s
		c.sizeSet = true
	}
	if !given {
		return c, usageErr("nothing to change; pass --enabled, --disabled or a setting (see: lyngbak previews config set --help)")
	}
	return c, nil
}

func (d previewsDeps) configSet(cmd *cobra.Command, args []string, f previewSetFlags) error {
	fs := cmd.Flags()
	c, err := parsePreviewFlags(fs, f)
	if err != nil {
		return err
	}
	t, err := d.target(cmd, args)
	if err != nil {
		return err
	}
	cur, configured, err := t.client.GetPreviewConfig(t.ctx, t.app.UUID)
	if err != nil {
		return err
	}
	if !configured {
		cur = defaultPreviewConfig()
	}
	u := &c.u
	if err := checkPreviewTrigger(fs, f, cur, u); err != nil {
		return err
	}
	if err := d.resolvePreviewPlacement(t, fs, f, cur, u); err != nil {
		return err
	}
	if fs.Changed("clone-vars") || fs.Changed("clone-secret-files") || fs.Changed("clone-security") {
		u.CloneSettings = mergedCloneSettings(cur.CloneSettings, fs, f)
	}

	enabled := cur.Enabled
	if u.Enabled != nil {
		enabled = *u.Enabled
	}
	mode := cur.ResourceMode
	if u.ResourceMode != "" {
		mode = u.ResourceMode
	}
	pays := enabled && previewsPayPerUse(mode, t.app)
	startsPaying := pays && (!configured || !cur.Enabled || mode != cur.ResourceMode)
	errOut := cmd.ErrOrStderr()
	if enabled && !cur.Enabled && t.app.DeploymentMethod != "" && t.app.DeploymentMethod != "github" {
		fmt.Fprintf(errOut, "%s preview environments are only created for apps deployed from GitHub; app %q deploys by %s.\n", ui.Yellow(errOut, "Note:"),
			t.app.Name, strings.ReplaceAll(t.app.DeploymentMethod, "_", " "))
	}
	if startsPaying || (pays && c.sizeSet) {
		if err := d.confirmPreviewSpend(cmd, t, cur, u, startsPaying, f.yes); err != nil {
			return err
		}
	}

	saved, err := t.client.UpdatePreviewConfig(t.ctx, t.app.UUID, *u)
	if err != nil {
		if exitCodeOf(err) == exit.CodePermissionDenied && startsPaying {
			return exit.New(exit.CodePermissionDenied, "the token cannot put preview environments on Usage Billing; it needs the apps:manage permission ("+err.Error()+")")
		}
		return maybeDone(err, "saved", "lyngbak previews config "+t.app.Name)
	}
	out := cmd.OutOrStdout()
	names := previewNames(t, cur, saved)
	after := previewConfigLines(saved, t.app, names)
	if !configured {
		fmt.Fprintf(out, "Configured preview environments of %q:\n", t.app.Name)
		for _, l := range after {
			fmt.Fprintf(out, "  %-15s %s\n", l.label+":", l.value)
		}
		return nil
	}
	before := previewConfigLines(cur, t.app, names)
	was := make(map[string]string, len(before))
	for _, l := range before {
		was[l.label] = l.value
	}
	var diffs []string
	for _, l := range after {
		if old, ok := was[l.label]; ok && old != l.value {
			diffs = append(diffs, fmt.Sprintf("  %-15s %s → %s", l.label+":", old, l.value))
		} else if !ok {
			diffs = append(diffs, fmt.Sprintf("  %-15s %s", l.label+":", l.value))
		}
	}
	if len(diffs) == 0 {
		fmt.Fprintf(out, "Preview config of %q unchanged.\n", t.app.Name)
		return nil
	}
	fmt.Fprintf(out, "Changed the preview config of %q:\n%s\n", t.app.Name, strings.Join(diffs, "\n"))
	return nil
}

// defaultPreviewConfig is what a first PUT starts from.
func defaultPreviewConfig() *api.PreviewConfig {
	days, keep := 14, 7
	return &api.PreviewConfig{
		ResourceMode: "parent", TriggerMode: "pull_request", TriggerFilter: "auto",
		AutoDeployOnPush: true, CleanupOnPRMerge: true, InactivityDays: &days, RetentionDays: &keep,
		RetentionMode: "after_pr_close", CommentOnGitHub: true,
	}
}

// checkPreviewTrigger validates the trigger, filter and comment flags
// against the current config and fills in the filter value's field.
func checkPreviewTrigger(fs interface{ Changed(string) bool }, f previewSetFlags, cur *api.PreviewConfig, u *api.PreviewConfigUpdate) error {
	trigger := firstNonEmpty(u.TriggerMode, cur.TriggerMode, "pull_request")
	filter := firstNonEmpty(u.TriggerFilter, cur.TriggerFilter, "auto")
	if trigger == "every_branch" && (filter == "label" || filter == "pr_name_pattern") && (u.TriggerMode != "" || u.TriggerFilter != "") {
		return usageErr("--filter %s only applies to pull-request triggers; every-branch previews take --filter auto or branch", filterFlagName(filter))
	}
	if trigger == "every_branch" && u.CommentOnGitHub != nil && *u.CommentOnGitHub {
		return usageErr("every-branch previews have no pull request to comment on; drop --comment")
	}
	value := strings.TrimSpace(f.filterValue)
	if fs.Changed("filter-value") {
		switch filter {
		case "label":
			u.TriggerLabel = &value
		case "branch_pattern":
			u.BranchPattern = &value
		case "pr_name_pattern":
			u.PRNamePattern = &value
		default:
			return usageErr("--filter-value needs --filter label, branch or pr-name")
		}
		return nil
	}
	if u.TriggerFilter == "" {
		return nil
	}
	var have string
	switch filter {
	case "label":
		have = deref(cur.TriggerLabel)
	case "branch_pattern":
		have = deref(cur.BranchPattern)
	case "pr_name_pattern":
		have = deref(cur.PRNamePattern)
	default:
		// every-branch previews filter on a stored branch pattern even with
		// the filter on auto, so auto clears it.
		if trigger == "every_branch" && deref(cur.BranchPattern) != "" {
			empty := ""
			u.BranchPattern = &empty
		}
		return nil
	}
	if strings.TrimSpace(have) == "" {
		return usageErr("--filter %s needs --filter-value", filterFlagName(filter))
	}
	return nil
}

// resolvePreviewPlacement validates where previews run against the app,
// and maps --compute, --target-project and --size to the request.
func (d previewsDeps) resolvePreviewPlacement(t *appTarget, fs interface{ Changed(string) bool }, f previewSetFlags, cur *api.PreviewConfig, u *api.PreviewConfigUpdate) error {
	mode := firstNonEmpty(u.ResourceMode, cur.ResourceMode, "parent")
	if onUsageBilling(t.app) && mode != "parent" {
		return usageErr("app %q runs on Usage Billing without a compute, so its previews can only run like it: --resource parent", t.app.Name)
	}
	if mode == "existing" && !fs.Changed("compute") && deref(cur.ResourceID) == "" {
		return usageErr("--resource existing needs --compute NAME")
	}
	if (fs.Changed("tier") || fs.Changed("size")) && !previewsWithoutCompute(mode, t.app) {
		return usageErr("--tier and --size only apply to previews without a compute (--resource usage or pool, or an app on Usage Billing)")
	}
	if fs.Changed("compute") {
		rs, err := t.client.ListResources(t.ctx)
		if err != nil {
			return err
		}
		r, err := findCompute(rs, f.compute, boundWorkspaceLabel(t.client))
		if err != nil {
			return err
		}
		u.ResourceID = &r.UUID
	}
	if fs.Changed("target-project") {
		p := strings.TrimSpace(f.targetProject)
		if strings.EqualFold(p, "parent") {
			empty := ""
			u.ProjectID = &empty
		} else {
			ps, err := t.client.ListProjects(t.ctx)
			if err != nil {
				return err
			}
			proj, err := matchProject(ps, p, func() string { return boundWorkspaceLabel(t.client) })
			if err != nil {
				return err
			}
			u.ProjectID = &proj.UUID
		}
	}
	if u.Size != nil && *u.Size != "" {
		sizes, err := t.client.ListUsageSizes(t.ctx, "", "app")
		if err != nil {
			return err
		}
		size, ok := findPaidSize(sizes, *u.Size)
		if !ok {
			return usageErr("unknown size %q; available sizes: %s; see: lyngbak sizes", *u.Size, strings.Join(paidSizeIDs(sizes), ", "))
		}
		if u.Tier != "" && size.Tier != "" && size.Tier != u.Tier {
			return usageErr("size %s is a %s size, not %s; drop --tier or pick a %s size", size.ID, size.Tier, u.Tier, u.Tier)
		}
	}
	return nil
}

// previewsWithoutCompute reports placements where previews run without a
// compute, at their own tier and size.
func previewsWithoutCompute(mode string, app *api.App) bool {
	return mode == "pay_per_use" || mode == "workspace_pool" || (mode == "parent" && onUsageBilling(app))
}

// previewsPayPerUse reports placements billed per preview on Usage Billing;
// the workspace pool is covered by an enterprise contract.
func previewsPayPerUse(mode string, app *api.App) bool {
	return mode == "pay_per_use" || (mode == "parent" && app.Billing == "pay_per_use")
}

// confirmPreviewSpend shows what each preview will cost on Usage Billing
// and asks.
func (d previewsDeps) confirmPreviewSpend(cmd *cobra.Command, t *appTarget, cur *api.PreviewConfig, u *api.PreviewConfigUpdate, starts bool, yes bool) error {
	price := previewPrice(t, cur, u)
	var summary string
	if starts {
		summary = fmt.Sprintf("Preview environments of app %q will run on Usage Billing: each one is billed for its CPU and RAM while it exists, %s. Its cloned add-ons are billed at the app's add-on sizes.\n%s",
			t.app.Name, price, minimumNote)
	} else {
		summary = fmt.Sprintf("Preview environments of app %q run on Usage Billing; each one will be billed %s.", t.app.Name, price)
	}
	return confirmSpend(summary, "Save this preview config?", yes, d.interactive, cmd.InOrStdin(), cmd.ErrOrStderr())
}

// previewPrice is the size each preview runs at and its price, or
// priceNotAvailable when it cannot be found. A failed lookup only loses the
// price, so the confirmation still runs.
func previewPrice(t *appTarget, cur *api.PreviewConfig, u *api.PreviewConfigUpdate) string {
	sizes, err := t.client.ListUsageSizes(t.ctx, "", "app")
	if err != nil {
		return priceNotAvailable
	}
	id := deref(cur.Size)
	if u.Size != nil {
		id = *u.Size
	}
	tier := firstNonEmpty(u.Tier, cur.Tier)
	var size api.UsageSize
	found := false
	if id != "" {
		size, found = findPaidSize(sizes, id)
	} else if t.app.CPUSize > 0 && t.app.RAMSize > 0 {
		for _, s := range sizes {
			if !s.Free && s.CPU == t.app.CPUSize && s.RAMMB == int(t.app.RAMSize+0.5) && (tier == "" || s.Tier == tier) {
				size, found = s, true
				break
			}
		}
	}
	if !found {
		return "at the app's size (" + priceNotAvailable + ")"
	}
	return fmt.Sprintf("at %s (%s CPU, %s): %s each", size.ID, formatCPU(size.CPU), formatMiB(float64(size.RAMMB)), sizePrice(size))
}

// mergedCloneSettings is the current clone_settings with the clone flags
// applied; the API replaces the hash as a whole.
func mergedCloneSettings(cur map[string]json.RawMessage, fs interface{ Changed(string) bool }, f previewSetFlags) map[string]any {
	m := make(map[string]any, len(cur)+3)
	for k, v := range cur {
		m[k] = v
	}
	for _, c := range []struct {
		flag, key string
		v         bool
	}{{"clone-vars", "clone_variables", f.cloneVars}, {"clone-secret-files", "clone_secret_files", f.cloneSecretFiles}, {"clone-security", "clone_security", f.cloneSecurity}} {
		if fs.Changed(c.flag) {
			m[c.key] = c.v
		}
	}
	return m
}

// previewLine is one labelled value of the config view.
type previewLine struct{ label, value string }

// previewNameMaps resolve the compute and project UUIDs a config names.
type previewNameMaps struct{ computes, projects map[string]string }

// previewNames looks up the names of the computes and projects the configs
// name; a failed lookup leaves the UUID shown.
func previewNames(t *appTarget, cfgs ...*api.PreviewConfig) previewNameMaps {
	n := previewNameMaps{computes: map[string]string{}, projects: map[string]string{}}
	var needCompute, needProject bool
	for _, c := range cfgs {
		needCompute = needCompute || deref(c.ResourceID) != ""
		needProject = needProject || deref(c.ProjectID) != ""
	}
	if needCompute {
		if rs, err := t.client.ListResources(t.ctx); err == nil {
			for _, r := range rs {
				n.computes[strings.ToLower(r.UUID)] = r.Name
			}
		}
	}
	if needProject {
		n.projects = projectNames(t.ctx, t.client)
	}
	return n
}

func (n previewNameMaps) name(m map[string]string, uuid string) string {
	if name := m[strings.ToLower(uuid)]; name != "" {
		return name
	}
	return uuid
}

// previewConfigLines renders a config, in a fixed order so two renders
// can be compared line by line.
func previewConfigLines(c *api.PreviewConfig, app *api.App, n previewNameMaps) []previewLine {
	state := "off"
	if c.Enabled {
		state = "on"
	}
	lines := []previewLine{
		{"Previews", state},
		{"Runs on", previewPlacement(c, app, n)},
	}
	if previewsWithoutCompute(c.ResourceMode, app) {
		size := deref(c.Size)
		if size == "" {
			size = "the app's size"
		}
		lines = append(lines, previewLine{"Size", fmt.Sprintf("%s (%s CPU)", size, dash(c.Tier))})
	}
	project := "the app's project"
	if p := deref(c.ProjectID); p != "" {
		project = "project " + n.name(n.projects, p)
	}
	lines = append(lines,
		previewLine{"Lands in", project},
		previewLine{"Created for", previewTrigger(c)},
		previewLine{"Auto-deploy", onOff(c.AutoDeployOnPush)},
		previewLine{"Cleaned up", previewCleanup(c)},
		previewLine{"Kept for", previewRetention(c)},
	)
	if c.TriggerMode != "every_branch" {
		lines = append(lines, previewLine{"PR comment", onOff(c.CommentOnGitHub)})
	}
	lines = append(lines, previewLine{"Clones", previewClones(c.CloneSettings)})
	return lines
}

func previewPlacement(c *api.PreviewConfig, app *api.App, n previewNameMaps) string {
	switch c.ResourceMode {
	case "parent":
		switch {
		case app.Billing == "pay_per_use":
			return "where the app runs (Usage Billing, billed per preview)"
		case app.Billing == "workspace_pool":
			return "where the app runs (workspace pool)"
		case app.Compute != nil && app.Compute.Name != "":
			return "where the app runs (compute " + app.Compute.Name + ")"
		}
		return "where the app runs"
	case "existing":
		return "compute " + dash(n.name(n.computes, deref(c.ResourceID)))
	case "pay_per_use":
		return "Usage Billing, without a compute (billed per preview)"
	case "workspace_pool":
		return "the workspace pool, without a compute"
	}
	return dash(c.ResourceMode)
}

func previewTrigger(c *api.PreviewConfig) string {
	if c.TriggerMode == "every_branch" {
		if p := deref(c.BranchPattern); p != "" {
			return fmt.Sprintf("every pushed branch matching %q", p)
		}
		return "every pushed branch"
	}
	switch c.TriggerFilter {
	case "label":
		return fmt.Sprintf("pull requests labelled %q", deref(c.TriggerLabel))
	case "branch_pattern":
		return fmt.Sprintf("pull requests from branches matching %q", deref(c.BranchPattern))
	case "pr_name_pattern":
		return fmt.Sprintf("pull requests titled like %q", deref(c.PRNamePattern))
	}
	return "every pull request (not drafts)"
}

func previewCleanup(c *api.PreviewConfig) string {
	var when []string
	if c.TriggerMode != "every_branch" {
		if c.CleanupOnPRMerge {
			when = append(when, "on merge")
		}
		if c.CleanupOnPRClose {
			when = append(when, "on close")
		}
	}
	if c.CleanupOnBranchDelete {
		when = append(when, "on branch delete")
	}
	if c.CleanupOnInactivity {
		when = append(when, fmt.Sprintf("after %s without a commit", count(derefInt(c.InactivityDays, 14), "day", "days")))
	}
	if len(when) == 0 {
		return "only when it expires"
	}
	return strings.Join(when, ", ")
}

func previewRetention(c *api.PreviewConfig) string {
	days := count(derefInt(c.RetentionDays, 7), "day", "days")
	if c.RetentionMode == "from_creation" {
		return days + " from creation"
	}
	return days + " after the pull request closes"
}

func previewClones(cs map[string]json.RawMessage) string {
	parts := make([]string, 0, 3)
	for _, c := range []struct{ key, label string }{{"clone_variables", "variables"}, {"clone_secret_files", "secret files"}, {"clone_security", "security"}} {
		if string(cs[c.key]) != "false" {
			parts = append(parts, c.label)
		}
	}
	for _, c := range []struct{ key, all, some string }{{"addons", "add-ons", "selected add-ons"}, {"cronjobs", "cron jobs", "selected cron jobs"}} {
		if previewSelects(cs[c.key]) {
			parts = append(parts, c.some)
		} else {
			parts = append(parts, c.all)
		}
	}
	return strings.Join(parts, ", ")
}

// previewSelects reports a clone_settings addons or cronjobs entry that
// picks some of them; absent or empty clones them all.
func previewSelects(raw json.RawMessage) bool {
	var m map[string]json.RawMessage
	return json.Unmarshal(raw, &m) == nil && len(m) > 0
}

func filterFlagName(apiFilter string) string {
	for k, v := range previewFilterFlag {
		if v == apiFilter {
			return k
		}
	}
	return apiFilter
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
