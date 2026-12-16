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
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

// minDeploymentPrefix is the shortest deployment ID prefix accepted; the
// list shows IDs at this length.
const minDeploymentPrefix = 8

const deploymentsAppHelp = "The app is the positional APP, then --app / $LYNGBAK_APP, then the directory's\n" +
	".lyngbak.yaml, then the current repo's `lyngbak` git remote, then an interactive\n" +
	"picker (terminal only)."

const deploymentIDHelp = "ID is a full deployment UUID or a unique prefix of at least 8 characters, as\n" +
	"shown by `lyngbak deployments`."

type deploymentsCmd struct {
	newClient   clientFactory
	git         localgit.Git
	interactive func(io.Reader) bool
	sel         appSelector
}

func newDeploymentsCmd() *cobra.Command {
	return newDeploymentsCmdWith(func(t string) *api.Client { return api.NewClient(t) }, localgit.New(), isTTY)
}

// newDeploymentsCmdWith takes the terminal check as a parameter so tests
// can drive the confirmation prompts with a plain reader.
func newDeploymentsCmdWith(newClient clientFactory, git localgit.Git, interactive func(io.Reader) bool) *cobra.Command {
	d := &deploymentsCmd{
		newClient:   newClient,
		git:         git,
		interactive: interactive,
		sel:         appSelector{remote: defaultRemote},
	}
	var list deploymentsListOptions

	cmd := withJSON(&cobra.Command{
		Use:   "deployments [APP]",
		Short: "List, inspect, redeploy, roll back and cancel an app's deployments",
		Long: "Work with the deployments (builds) of a Lyngbak app.\n\n" +
			"With no subcommand it lists the app's deployments, newest first, like\n" +
			"`lyngbak deployments list`.\n\n" +
			deploymentsAppHelp + "\n\n" + deploymentIDHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.runList(cmd, args, list)
		},
	})
	cmd.PersistentFlags().StringVarP(&d.sel.app, "app", "a", "", "App name or UUID (also reads $LYNGBAK_APP)")
	cmd.PersistentFlags().StringVarP(&d.sel.project, "project", "p", "", "Disambiguate the app by project name or UUID")
	cmd.PersistentFlags().StringVarP(&d.sel.workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	cmd.PersistentFlags().StringVar(&d.sel.remote, "remote", defaultRemote, "Git remote name to infer the app from")
	list.bind(cmd)

	cmd.AddCommand(d.newListCmd())
	cmd.AddCommand(d.newGetCmd())
	cmd.AddCommand(d.newLogsCmd())
	cmd.AddCommand(d.newRollbackCmd())
	cmd.AddCommand(d.newCancelCmd())
	cmd.AddCommand(d.newRedeployCmd())
	return cmd
}

type deploymentsListOptions struct {
	status string
	period string
}

func (o *deploymentsListOptions) bind(cmd *cobra.Command) {
	cmd.Flags().StringVar(&o.status, "status", "", "Only deployments in this state: "+strings.Join(api.DeploymentStates, ", "))
	cmd.Flags().StringVar(&o.period, "period", "", "Only deployments created within: "+strings.Join(api.DeploymentPeriods, ", "))
}

func (d *deploymentsCmd) newListCmd() *cobra.Command {
	var list deploymentsListOptions
	cmd := withJSON(&cobra.Command{
		Use:     "list [APP]",
		Aliases: []string{"ls"},
		Short:   "List an app's deployments, newest first",
		Long: "List the deployments of a Lyngbak app, newest first, as ID | STATE | BRANCH |\n" +
			"COMMIT | CREATED. IDs are shown as their first 8 characters, which the other\n" +
			"deployments commands accept.\n\n" +
			"--status and --period narrow the list.\n\n" + deploymentsAppHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.runList(cmd, args, list)
		},
	})
	list.bind(cmd)
	return cmd
}

func (d *deploymentsCmd) newGetCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "get ID [APP]",
		Short:         "Show one deployment",
		Long:          "Show the state, source and timestamps of one deployment.\n\n" + deploymentIDHelp + "\n\n" + deploymentsAppHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.runGet(cmd, args)
		},
	})
}

func (d *deploymentsCmd) newLogsCmd() *cobra.Command {
	var follow bool
	cmd := &cobra.Command{
		Use:   "logs ID [APP]",
		Short: "Print a deployment's build log",
		Long: "Print the stored build log of a deployment. The log is stored shortly after\n" +
			"the build finishes.\n\n" +
			"--follow streams the live build log instead, until the build finishes or you\n" +
			"press Ctrl-C (which exits 0; the build continues). The live stream is only\n" +
			"available while the build runs and for a short time after. A failed build\n" +
			"exits non-zero.\n\n" + deploymentIDHelp + "\n\n" + deploymentsAppHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.runLogs(cmd, args, follow)
		},
	}
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "Stream the live build log until the build finishes (Ctrl-C stops)")
	return cmd
}

func (d *deploymentsCmd) newRollbackCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "rollback ID [APP]",
		Short: "Roll the app back to an earlier deployment",
		Long: "Redeploy the image an earlier deployment built. Only a finished, successful\n" +
			"deployment made with the app's current deployment method can be rolled back to.\n\n" +
			"You are asked to confirm. Pass --yes to skip the prompt (required when there\n" +
			"is no terminal, e.g. in CI). The API token needs the apps:deploy permission.\n\n" +
			deploymentIDHelp + "\n\n" + deploymentsAppHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.runRollback(cmd, args, yes)
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Roll back without the confirmation prompt")
	return cmd
}

func (d *deploymentsCmd) newCancelCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   "cancel [ID] [APP]",
		Short: "Cancel a running deployment",
		Long: "Cancel a running deployment. Without ID, the app's running deployment is\n" +
			"cancelled. With a single argument, it is taken as ID when it looks like one\n" +
			"(hex digits and dashes, 8 or more), otherwise as APP; name the app with --app\n" +
			"to be explicit.\n\n" +
			"You are asked to confirm. Pass --yes to skip the prompt (required when there\n" +
			"is no terminal, e.g. in CI). The API token needs the apps:deploy permission.\n\n" +
			deploymentIDHelp + "\n\n" + deploymentsAppHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.runCancel(cmd, args, yes)
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Cancel without the confirmation prompt")
	return cmd
}

func (d *deploymentsCmd) newRedeployCmd() *cobra.Command {
	var req api.RedeployRequest
	cmd := &cobra.Command{
		Use:   "redeploy [APP]",
		Short: "Start a new deployment of the app's connected source",
		Long: "Start a new build and deployment of the app from its connected source (the\n" +
			"last pushed code, GitHub repository or registry image). It does not upload\n" +
			"the current directory; use `lyngbak deploy` for that.\n\n" +
			"--branch, --commit and --tag pick what to deploy where the deployment method\n" +
			"supports it. The API token needs the apps:deploy permission.\n\n" + deploymentsAppHelp,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.runRedeploy(cmd, args, req)
		},
	}
	cmd.Flags().StringVar(&req.Branch, "branch", "", "Branch to deploy (GitHub deployments)")
	cmd.Flags().StringVar(&req.CommitSHA, "commit", "", "Commit SHA to deploy (git and GitHub deployments)")
	cmd.Flags().StringVar(&req.CustomTag, "tag", "", "Image tag to deploy")
	return cmd
}

// setup binds the workspace and resolves the target app. appArg is the
// positional APP ("" when absent).
func (d *deploymentsCmd) setup(cmd *cobra.Command, appArg string) (context.Context, *api.Client, *api.App, error) {
	sel := d.sel
	if appArg != "" {
		sel.app = appArg
	}
	t, err := openAppTarget(cmd, d.newClient, d.git, sel)
	if err != nil {
		return nil, nil, nil, err
	}
	return t.ctx, t.client, t.app, nil
}

func (d *deploymentsCmd) runList(cmd *cobra.Command, args []string, opts deploymentsListOptions) error {
	opts, err := opts.validate()
	if err != nil {
		return err
	}
	ctx, client, app, err := d.setup(cmd, argAt(args, 0))
	if err != nil {
		return err
	}
	return listDeployments(cmd, ctx, client, appDeploymentOwner(app), opts, "deploy the current directory with: lyngbak deploy "+app.Name)
}

// validate trims the filters and refuses unknown values before any request.
func (o deploymentsListOptions) validate() (deploymentsListOptions, error) {
	o.status = strings.TrimSpace(o.status)
	o.period = strings.TrimSpace(o.period)
	if o.status != "" && !slices.Contains(api.DeploymentStates, o.status) {
		return o, exit.New(exit.CodeUsage, "invalid --status "+o.status+"; use one of: "+strings.Join(api.DeploymentStates, ", "))
	}
	if o.period != "" && !slices.Contains(api.DeploymentPeriods, o.period) {
		return o, exit.New(exit.CodeUsage, "invalid --period "+o.period+"; use one of: "+strings.Join(api.DeploymentPeriods, ", "))
	}
	return o, nil
}

// listDeployments prints o's deployments as a table; emptyHint follows
// "No deployments of NAME yet; " when there are none.
func listDeployments(cmd *cobra.Command, ctx context.Context, client *api.Client, o deploymentOwner, opts deploymentsListOptions, emptyHint string) error {
	ds, err := client.ListDeploymentsOf(ctx, o.owner, api.ListDeploymentsOptions{Status: opts.status, Period: opts.period})
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, ds)
	}
	out := cmd.OutOrStdout()
	if len(ds) == 0 {
		if opts.status != "" || opts.period != "" {
			fmt.Fprintf(out, "No deployments of %q match the filters.\n", o.name)
		} else {
			fmt.Fprintf(out, "No deployments of %q yet; %s\n", o.name, emptyHint)
		}
		return nil
	}
	tbl := output.NewTable([]string{"id", "state", "branch", "commit", "created"})
	for _, dep := range ds {
		tbl.Row(shortID(dep.UUID), dep.State, dash(deref(dep.Branch)), commitSummary(dep), formatTimestamp(dep.CreatedAt))
	}
	return tbl.Render(out)
}

func (d *deploymentsCmd) runGet(cmd *cobra.Command, args []string) error {
	ctx, client, app, err := d.setup(cmd, argAt(args, 1))
	if err != nil {
		return err
	}
	dep, err := findDeployment(ctx, client, appDeploymentOwner(app), args[0])
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, dep)
	}
	w := cmd.OutOrStdout()
	fmt.Fprintf(w, "ID:       %s\n", dep.UUID)
	fmt.Fprintf(w, "App:      %s\n", app.Name)
	fmt.Fprintf(w, "State:    %s\n", dep.State)
	fmt.Fprintf(w, "Branch:   %s\n", dash(deref(dep.Branch)))
	fmt.Fprintf(w, "Commit:   %s\n", dash(deref(dep.CommitSHA)))
	if dep.CommitMessage != nil && strings.TrimSpace(*dep.CommitMessage) != "" {
		fmt.Fprintf(w, "Message:  %s\n", firstLine(*dep.CommitMessage))
	}
	fmt.Fprintf(w, "Created:  %s\n", formatTimestamp(dep.CreatedAt))
	fmt.Fprintf(w, "Updated:  %s\n", formatTimestamp(dep.UpdatedAt))
	if dep.LogsStoredAt != nil && *dep.LogsStoredAt != "" {
		fmt.Fprintf(w, "Logs:     stored %s\n", formatTimestamp(*dep.LogsStoredAt))
	} else {
		fmt.Fprintln(w, "Logs:     not stored")
	}
	return nil
}

func (d *deploymentsCmd) runLogs(cmd *cobra.Command, args []string, follow bool) error {
	ctx, client, app, err := d.setup(cmd, argAt(args, 1))
	if err != nil {
		return err
	}
	dep, err := findDeployment(ctx, client, appDeploymentOwner(app), args[0])
	if err != nil {
		return err
	}
	id := dep.UUID
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	if noBuildLog(app) {
		fmt.Fprintf(errOut, "App %q runs a %s image: its deployments pull the image and have no build log.\n", app.Name, strings.ReplaceAll(app.DeploymentMethod, "_", " "))
		return nil
	}
	// The live stream only exists while a build runs; for a finished one
	// the server waits for a build pod that never starts.
	if follow && finishedState(dep.State) {
		fmt.Fprintf(errOut, "Deployment %s is %s; showing its stored build log.\n", shortID(id), dep.State)
		follow = false
	}
	if !follow {
		logs, err := client.DeploymentLogs(ctx, app.UUID, id)
		if err != nil {
			if errors.Is(err, api.ErrLogsNotStored) {
				if dep.LogsStoredAt != nil && *dep.LogsStoredAt != "" {
					return exit.New(exit.CodeNotFound, fmt.Sprintf(
						"the server has no build log for deployment %s, although it reports one stored at %s; it may have been removed from storage",
						shortID(id), formatTimestamp(*dep.LogsStoredAt)))
				}
				return exit.New(exit.CodeNotFound, fmt.Sprintf(
					"the build log of deployment %s is not stored yet; it is stored shortly after the build finishes; while it runs, stream it with: lyngbak deployments logs %s --follow",
					shortID(id), shortID(id)))
			}
			return err
		}
		fmt.Fprint(out, logs)
		if logs != "" && !strings.HasSuffix(logs, "\n") {
			fmt.Fprintln(out)
		}
		return nil
	}

	// Ctrl-C only stops the watching: the build continues server-side, so
	// it exits 0 like `lyngbak logs --follow`.
	fctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return followBuild(fctx, client, app.UUID, id, out, errOut)
}

// followBuild streams one build's log: log lines to out, progress to
// errOut. A finished build ends it; a failed build or a stream error is an
// error; a cancelled ctx is a clean stop.
func followBuild(ctx context.Context, client *api.Client, appUUID, id string, out, errOut io.Writer) error {
	var completed bool
	var failed, streamErr, lastWaiting string
	err := client.StreamDeploymentLogs(ctx, appUUID, id, func(ev api.BuildEvent) error {
		switch {
		case ev.Log != "":
			fmt.Fprintln(out, strings.TrimSuffix(ev.Log, "\n"))
		case ev.Error != "":
			streamErr = ev.Error
			fmt.Fprintln(errOut, "Build log stream error: "+ev.Error)
		case ev.Status == "waiting":
			line := "Waiting for the build to start…"
			if ev.Message != "" {
				line = "Waiting: " + ev.Message
			}
			if line != lastWaiting {
				fmt.Fprintln(errOut, line)
				lastWaiting = line
			}
		case ev.Status == "streaming":
			fmt.Fprintln(errOut, "Build started.")
		case ev.Status == "completed":
			completed = true
			msg := "Build completed."
			if ev.AppURL != "" {
				msg += " " + ev.AppURL
			}
			fmt.Fprintln(errOut, msg)
		case ev.Status == "failed":
			failed = ev.Message
			if failed == "" {
				failed = "no reason given"
			}
		}
		return nil
	})
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		return err
	}
	switch {
	case failed != "":
		return exit.New(exit.CodeGeneral, "build failed: "+failed)
	case completed:
		return nil
	case streamErr != "":
		return exit.New(exit.CodeGeneral, fmt.Sprintf(
			"build log stream failed: %s; the live stream is only available while the build runs and shortly after; read the stored log with: lyngbak deployments logs %s",
			streamErr, shortID(id)))
	}
	fmt.Fprintf(errOut, "The stream ended before the build finished; check its state with: lyngbak deployments get %s\n", shortID(id))
	return nil
}

func (d *deploymentsCmd) runRollback(cmd *cobra.Command, args []string, yes bool) error {
	ctx, client, app, err := d.setup(cmd, argAt(args, 1))
	if err != nil {
		return err
	}
	return rollbackDeployment(cmd, ctx, client, d.interactive, yes, appDeploymentOwner(app), args[0])
}

// rollbackDeployment confirms and starts the rollback of o to the
// deployment ident names.
func rollbackDeployment(cmd *cobra.Command, ctx context.Context, client *api.Client, interactive func(io.Reader) bool, yes bool, o deploymentOwner, ident string) error {
	dep, err := findDeployment(ctx, client, o, ident)
	if err != nil {
		return err
	}
	errOut := cmd.ErrOrStderr()
	if err := confirmDestructive(cmd, client, interactive, yes, destructive{
		verb: "roll back", what: fmt.Sprintf("%s %q", o.kind, o.name), prep: "to", target: "deployment " + dep.UUID, items: deploymentSummary(dep),
	}); err != nil {
		return err
	}
	msg, err := client.RollbackDeploymentOf(ctx, o.owner, dep.UUID)
	if err != nil {
		return deployActionError(err, "roll back", "started", o.list)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Rollback of %q to deployment %s started.\n", o.name, shortID(dep.UUID))
	printServerMessage(msg, errOut)
	return nil
}

func (d *deploymentsCmd) runCancel(cmd *cobra.Command, args []string, yes bool) error {
	var idArg, appArg string
	switch len(args) {
	case 2:
		idArg, appArg = args[0], args[1]
	case 1:
		if looksLikeDeploymentID(args[0]) {
			idArg = args[0]
		} else {
			appArg = args[0]
		}
	}
	ctx, client, app, err := d.setup(cmd, appArg)
	if err != nil {
		return err
	}
	return cancelDeployment(cmd, ctx, client, d.interactive, yes, appDeploymentOwner(app), idArg)
}

// cancelDeployment confirms and cancels the deployment idArg names, or o's
// only running deployment when idArg is empty.
func cancelDeployment(cmd *cobra.Command, ctx context.Context, client *api.Client, interactive func(io.Reader) bool, yes bool, o deploymentOwner, idArg string) error {
	var dep *api.Deployment
	var err error
	if idArg != "" {
		dep, err = findDeployment(ctx, client, o, idArg)
	} else {
		dep, err = runningDeployment(ctx, client, o)
	}
	if err != nil {
		return err
	}
	errOut := cmd.ErrOrStderr()
	if err := confirmDestructive(cmd, client, interactive, yes, destructive{
		verb: "cancel", what: "deployment " + dep.UUID, prep: "of", target: fmt.Sprintf("%s %q", o.kind, o.name), items: deploymentSummary(dep),
	}); err != nil {
		return err
	}
	msg, err := client.CancelDeploymentOf(ctx, o.owner, dep.UUID)
	if err != nil {
		return deployActionError(err, "cancel deployments", "cancelled", o.show(shortID(dep.UUID)))
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Cancelling deployment %s of %q.\n", shortID(dep.UUID), o.name)
	printServerMessage(msg, errOut)
	return nil
}

func (d *deploymentsCmd) runRedeploy(cmd *cobra.Command, args []string, req api.RedeployRequest) error {
	req.Branch = strings.TrimSpace(req.Branch)
	req.CommitSHA = strings.TrimSpace(req.CommitSHA)
	req.CustomTag = strings.TrimSpace(req.CustomTag)
	ctx, client, app, err := d.setup(cmd, argAt(args, 0))
	if err != nil {
		return err
	}
	errOut := cmd.ErrOrStderr()
	// Only apps built from a repository, a registry image or a parent image
	// can be redeployed; a git-push app is rebuilt
	// by pushing.
	if app.DeploymentMethod == "git_push" {
		return exit.New(exit.CodeUsage, fmt.Sprintf("app %q deploys by git push, so there is nothing to redeploy on the server; push a build with: lyngbak deploy %s", app.Name, app.Name))
	}
	msg, err := client.Redeploy(ctx, app.UUID, req)
	if err != nil {
		return deployActionError(err, "deploy", "started", "lyngbak deployments "+app.Name)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Deployment of %q started.\n", app.Name)
	printServerMessage(msg, errOut)
	switch app.DeploymentMethod {
	case "container_registry":
		fmt.Fprintln(errOut, "The image is pulled again; there is no build to follow.")
	case "parent_image":
		fmt.Fprintln(errOut, "The app is rebuilt from its parent image; no deployment is listed for it.")
	default:
		fmt.Fprintf(errOut, "Find its ID with `lyngbak deployments %s`, then follow the build with `lyngbak deployments logs ID %s --follow`.\n", app.Name, app.Name)
	}
	return nil
}

// noBuildLog reports apps whose deployments run an existing image, so no
// build log exists.
func noBuildLog(app *api.App) bool {
	return app.DeploymentMethod == "container_registry" || app.DeploymentMethod == "parent_image"
}

// finishedState reports deployment states with no running build.
func finishedState(state string) bool {
	switch state {
	case "completed", "failed", "cancelled":
		return true
	}
	return false
}

// deployActionError names the missing permission on a 403 and warns, on a
// transport failure, that the action may have happened anyway.
func deployActionError(err error, action, done, check string) error {
	if exitCodeOf(err) == exit.CodePermissionDenied {
		return exit.New(exit.CodePermissionDenied, "the token cannot "+action+"; it needs the apps:deploy permission ("+err.Error()+")")
	}
	return maybeDone(err, done, check)
}

// deploymentSummary is the confirmation detail of a deployment.
func deploymentSummary(dep *api.Deployment) []string {
	lines := []string{"State:     " + dep.State}
	if b := deref(dep.Branch); b != "" {
		lines = append(lines, "Branch:    "+b)
	}
	if c := commitSummary(*dep); c != dash("") {
		lines = append(lines, "Commit:    "+c)
	}
	return append(lines, "Created:   "+formatTimestamp(dep.CreatedAt))
}

func printServerMessage(msg string, w io.Writer) {
	if msg = strings.TrimSpace(msg); msg != "" {
		fmt.Fprintln(w, msg)
	}
}

// deploymentOwner is what deployments belong to (an app or a static site)
// with the commands the messages point to.
type deploymentOwner struct {
	kind   string // "app", "site"
	name   string
	owner  api.Owner
	single bool                   // GET <owner>/deployments/{id} exists
	list   string                 // lists the deployments
	cancel string                 // cancels one; ID is the placeholder
	show   func(id string) string // shows one deployment
}

func appDeploymentOwner(app *api.App) deploymentOwner {
	return deploymentOwner{
		kind: "app", name: app.Name, owner: api.AppOwner(app.UUID), single: true,
		list:   "lyngbak deployments " + app.Name,
		cancel: "lyngbak deployments cancel ID " + app.Name,
		show:   func(id string) string { return "lyngbak deployments get " + id + " " + app.Name },
	}
}

// findDeployment returns the deployment ident names. A full UUID is
// fetched where the owner has the endpoint; a prefix is matched in the
// list, whose items carry the same fields as the detail.
func findDeployment(ctx context.Context, client *api.Client, o deploymentOwner, ident string) (*api.Deployment, error) {
	ident = strings.TrimSpace(ident)
	if o.single && uuidPattern.MatchString(ident) {
		return client.GetDeploymentOf(ctx, o.owner, ident)
	}
	return matchDeploymentPrefix(ctx, client, o, ident)
}

func matchDeploymentPrefix(ctx context.Context, client *api.Client, o deploymentOwner, prefix string) (*api.Deployment, error) {
	if len(prefix) < minDeploymentPrefix {
		return nil, exit.New(exit.CodeUsage, fmt.Sprintf("deployment ID %q is too short; give the full UUID or at least %d characters", prefix, minDeploymentPrefix))
	}
	ds, err := client.ListDeploymentsOf(ctx, o.owner, api.ListDeploymentsOptions{})
	if err != nil {
		return nil, err
	}
	var matches []api.Deployment
	for _, dep := range ds {
		if strings.HasPrefix(strings.ToLower(dep.UUID), strings.ToLower(prefix)) {
			matches = append(matches, dep)
		}
	}
	switch len(matches) {
	case 0:
		return nil, exit.New(exit.CodeNotFound, fmt.Sprintf("no deployment of %s %q has an ID starting with %q; list them with: %s", o.kind, o.name, prefix, o.list))
	case 1:
		return &matches[0], nil
	}
	ids := make([]string, len(matches))
	for i, m := range matches {
		ids[i] = m.UUID
	}
	return nil, exit.New(exit.CodeUsage, fmt.Sprintf("deployment ID %q is ambiguous; it matches %s; give more characters", prefix, strings.Join(ids, ", ")))
}

// runningDeployment returns o's single running deployment.
func runningDeployment(ctx context.Context, client *api.Client, o deploymentOwner) (*api.Deployment, error) {
	ds, err := client.ListDeploymentsOf(ctx, o.owner, api.ListDeploymentsOptions{Status: "running"})
	if err != nil {
		return nil, err
	}
	switch len(ds) {
	case 0:
		return nil, exit.New(exit.CodeNotFound, fmt.Sprintf("%s %q has no running deployment to cancel", o.kind, o.name))
	case 1:
		return &ds[0], nil
	}
	ids := make([]string, len(ds))
	for i, dep := range ds {
		ids[i] = shortID(dep.UUID)
	}
	return nil, exit.New(exit.CodeUsage, fmt.Sprintf("%s %q has %d running deployments (%s); name the one to cancel: %s", o.kind, o.name, len(ds), strings.Join(ids, ", "), o.cancel))
}

// looksLikeDeploymentID reports whether s has the shape of a deployment
// UUID or a usable prefix of one.
func looksLikeDeploymentID(s string) bool {
	if len(s) < minDeploymentPrefix || len(s) > 36 {
		return false
	}
	for _, r := range strings.ToLower(s) {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r == '-') {
			return false
		}
	}
	return true
}

func argAt(args []string, i int) string {
	if i < len(args) {
		return args[i]
	}
	return ""
}

func shortID(id string) string {
	if len(id) > minDeploymentPrefix {
		return id[:minDeploymentPrefix]
	}
	return id
}

// commitSummary is the short SHA and the first line of the message,
// truncated for a table cell.
func commitSummary(dep api.Deployment) string {
	var parts []string
	if dep.CommitSHA != nil && *dep.CommitSHA != "" {
		sha := *dep.CommitSHA
		if len(sha) > 7 {
			sha = sha[:7]
		}
		parts = append(parts, sha)
	}
	if dep.CommitMessage != nil {
		if m := firstLine(*dep.CommitMessage); m != "" {
			if r := []rune(m); len(r) > 50 {
				m = string(r[:49]) + "…"
			}
			parts = append(parts, m)
		}
	}
	return dash(strings.Join(parts, " "))
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(s)
}

// formatTimestamp renders an API timestamp in local time, or the raw value
// when it does not parse.
func formatTimestamp(s string) string {
	if s == "" {
		return dash(s)
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return s
	}
	return t.Local().Format("2006-01-02 15:04")
}
