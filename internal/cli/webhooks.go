// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

const webhookEventsHelp = "Events (--events, comma-separated or repeated, or \"all\"):\n" +
	"  deploy_started, deploy_ended, app_unhealthy, app_crash_loop, app_stopped,\n" +
	"  app_state_changed, app_blocked, scaling_limit_reached, certificate_expiring,\n" +
	"  domain_verified, quota_alert, database_disk_alert, database_unhealthy,\n" +
	"  database_replica_rebuilt, vps_state_changed, vps_resized, vps_blocked,\n" +
	"  vps_balancer_unhealthy, vps_database_state_changed"

type webhooksDeps struct {
	newClient   clientFactory
	interactive func(io.Reader) bool
	terminalOut func(io.Writer) bool
	workspace   *string
}

func newWebhooksCmd() *cobra.Command {
	return newWebhooksCmdWith(func(t string) *api.Client { return api.NewClient(t) }, isTTY, isTerminalWriter)
}

func newWebhooksCmdWith(newClient clientFactory, interactive func(io.Reader) bool, terminalOut func(io.Writer) bool) *cobra.Command {
	var workspace string
	d := webhooksDeps{newClient: newClient, interactive: interactive, terminalOut: terminalOut, workspace: &workspace}
	cmd := withJSON(&cobra.Command{
		Use:     "webhooks",
		Aliases: []string{"webhook"},
		Short:   "Manage webhooks that receive platform events",
		Long: "Create, inspect, change and delete the workspace's webhooks, send a test\n" +
			"event, and list and retry deliveries. Without a subcommand, lists the\n" +
			"webhooks.\n\n" +
			"Requests are signed per the Standard Webhooks specification; the signing\n" +
			"secret is handed over once, when the webhook is created.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd)
		},
	})
	cmd.PersistentFlags().StringVarP(&workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	cmd.AddCommand(d.newListCmd(), d.newGetCmd(), d.newCreateCmd(), d.newUpdateCmd(), d.newDeleteCmd(),
		d.newTestCmd(), d.newDeliveriesCmd())
	return cmd
}

func (d webhooksDeps) session(cmd *cobra.Command) (context.Context, *api.Client, error) {
	ctx, client, _, err := openSession(cmd, d.newClient, appSelector{workspace: *d.workspace})
	return ctx, client, err
}

func (d webhooksDeps) target(cmd *cobra.Command, ident string) (context.Context, *api.Client, []api.Webhook, api.Webhook, error) {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return nil, nil, nil, api.Webhook{}, err
	}
	ws, err := client.ListWebhooks(ctx)
	if err != nil {
		return nil, nil, nil, api.Webhook{}, err
	}
	w, err := findWebhook(ws, ident, boundWorkspaceLabel(client))
	if err != nil {
		return nil, nil, nil, api.Webhook{}, err
	}
	return ctx, client, ws, w, nil
}

func findWebhook(ws []api.Webhook, ident, workspace string) (api.Webhook, error) {
	ident = strings.TrimSpace(ident)
	for _, w := range ws {
		if strings.EqualFold(w.UUID, ident) || w.Name == ident {
			if w.UUID == "" {
				return api.Webhook{}, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: webhook has no uuid")
			}
			return w, nil
		}
	}
	return api.Webhook{}, exit.New(exit.CodeNotFound, fmt.Sprintf("webhook %q not found in workspace %s; list them with: lyngbak webhooks", ident, workspace))
}

func (d webhooksDeps) newListCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "list",
		Aliases:       []string{"ls"},
		Short:         "List the webhooks",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd)
		},
	})
}

func (d webhooksDeps) list(cmd *cobra.Command) error {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	ws, err := client.ListWebhooks(ctx)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		for i := range ws {
			ws[i] = webhookForJSON(ws[i])
		}
		return printJSON(cmd, ws)
	}
	out := cmd.OutOrStdout()
	if len(ws) == 0 {
		fmt.Fprintf(out, "No webhooks in workspace %s; create one with: lyngbak webhooks create NAME --url URL --events EVENTS\n", boundWorkspaceLabel(client))
		return nil
	}
	var names map[string]string
	for _, w := range ws {
		if len(w.AppUUIDs) > 0 {
			names = appNamesByUUID(ctx, client)
			break
		}
	}
	tbl := output.NewTable([]string{"name", "url", "events", "apps", "enabled"})
	for _, w := range ws {
		tbl.Row(w.Name, webhookURL(w.URL), eventsLabel(w.EventFilter), webhookApps(w, names), yesNo(w.Enabled))
	}
	return tbl.Render(out)
}

func appNamesByUUID(ctx context.Context, client *api.Client) map[string]string {
	apps, _ := client.ListApps(ctx, api.ListAppsOptions{})
	return appNamesIndex(apps)
}

func appNamesIndex(apps []api.App) map[string]string {
	names := map[string]string{}
	for _, a := range apps {
		names[strings.ToLower(a.UUID)] = a.Name
	}
	return names
}

// webhookForJSON is w as the table shows it: a Slack URL's token path cut
// and the signing secret masked.
func webhookForJSON(w api.Webhook) api.Webhook {
	w.URL = webhookURL(w.URL)
	w.Secret = hideSecret(w.Secret, false)
	return w
}

func webhookURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Hostname(), "hooks.slack.com") {
		return raw
	}
	segments := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segments) < 2 {
		return raw
	}
	return u.Scheme + "://" + u.Host + "/" + segments[0] + "/…"
}

func appsLabel(uuids []string, names map[string]string) string {
	if len(uuids) == 0 {
		return "all"
	}
	labels := make([]string, len(uuids))
	for i, id := range uuids {
		labels[i] = id
		if n := names[strings.ToLower(id)]; n != "" {
			labels[i] = n
		}
	}
	return strings.Join(labels, ", ")
}

func webhookApps(w api.Webhook, names map[string]string) string {
	label := appsLabel(w.AppUUIDs, names)
	if w.IncludeReviewApps && len(w.AppUUIDs) > 0 {
		label += " +previews"
	}
	return label
}

func eventsLabel(events []string) string {
	if len(events) == 0 {
		return "-"
	}
	all := true
	for _, e := range api.WebhookEventTypes {
		if !slices.Contains(events, e) {
			all = false
			break
		}
	}
	if all {
		return "all"
	}
	return strings.Join(events, ", ")
}

func (d webhooksDeps) newGetCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:           "get NAME",
		Short:         "Show a webhook's settings",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, client, _, w, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			full, err := client.GetWebhook(ctx, w.UUID)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, webhookForJSON(*full))
			}
			var names map[string]string
			if len(full.AppUUIDs) > 0 {
				names = appNamesByUUID(ctx, client)
			}
			printWebhook(cmd.OutOrStdout(), *full, names)
			return nil
		},
	})
}

func printWebhook(w io.Writer, h api.Webhook, names map[string]string) {
	row := func(k, v string) { fmt.Fprintf(w, "%-10s %s\n", k+":", v) }
	row("Name", h.Name)
	row("UUID", h.UUID)
	row("URL", dash(webhookURL(h.URL)))
	row("Enabled", yesNo(h.Enabled))
	row("Events", eventsLabel(h.EventFilter))
	row("Apps", appsLabel(h.AppUUIDs, names))
	if len(h.AppUUIDs) > 0 {
		row("Previews", onOff(h.IncludeReviewApps))
	}
	row("Created", formatTimestamp(h.CreatedAt))
	row("Updated", formatTimestamp(h.UpdatedAt))
	row("Secret", "shown only at creation; to rotate it, delete the webhook and create it again")
}

func parseWebhookEvents(values []string) ([]string, error) {
	var events []string
	all := false
	for _, v := range values {
		for _, e := range strings.Split(v, ",") {
			e = strings.ToLower(strings.TrimSpace(e))
			switch {
			case e == "":
			case e == "all":
				all = true
			case !slices.Contains(api.WebhookEventTypes, e):
				return nil, exit.New(exit.CodeUsage, fmt.Sprintf("unknown event %q; choose from: %s, or all", e, strings.Join(api.WebhookEventTypes, ", ")))
			case !slices.Contains(events, e):
				events = append(events, e)
			}
		}
	}
	if all {
		if len(events) > 0 {
			return nil, exit.New(exit.CodeUsage, "--events all cannot be combined with event names")
		}
		events = slices.Clone(api.WebhookEventTypes)
	}
	if len(events) == 0 {
		return nil, exit.New(exit.CodeUsage, "--events needs at least one event, or all")
	}
	sort.Strings(events)
	return events, nil
}

func checkWebhookURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", exit.New(exit.CodeUsage, fmt.Sprintf("invalid --url %q; expected an http or https URL", raw))
	}
	return s, nil
}

func resolveWebhookApps(ctx context.Context, client *api.Client, apps []api.App, idents []string) ([]string, error) {
	var uuids []string
	for _, ident := range idents {
		ident = strings.TrimSpace(ident)
		var hits []api.App
		for _, a := range apps {
			if strings.EqualFold(a.UUID, ident) || a.Name == ident {
				hits = append(hits, a)
			}
		}
		switch {
		case len(hits) == 0:
			return nil, exit.New(exit.CodeNotFound, fmt.Sprintf("app %q not found in workspace %s", ident, boundWorkspaceLabel(client)))
		case len(hits) > 1:
			projects := projectNames(ctx, client)
			where := make([]string, len(hits))
			for i, h := range hits {
				where[i] = fmt.Sprintf("%s (project %s)", h.UUID, bucketProject(projects, h.ProjectID))
			}
			return nil, exit.New(exit.CodeUsage, fmt.Sprintf("%d apps are named %q; pass a UUID: %s", len(hits), ident, strings.Join(where, ", ")))
		case hits[0].UUID == "":
			return nil, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: app has no uuid")
		}
		if !slices.Contains(uuids, hits[0].UUID) {
			uuids = append(uuids, hits[0].UUID)
		}
	}
	sort.Strings(uuids)
	return uuids, nil
}

type webhookCreateFlags struct {
	url, secretFile    string
	events, apps       []string
	previews, disabled bool
}

func (d webhooksDeps) newCreateCmd() *cobra.Command {
	var f webhookCreateFlags
	cmd := &cobra.Command{
		Use:   "create NAME --url URL --events E1,E2|all [--app APP]... [--previews] [--disabled] [--secret-file PATH]",
		Short: "Create a webhook",
		Long: "Create a webhook that receives the chosen events as signed HTTP POSTs.\n\n" +
			webhookEventsHelp + "\n\n" +
			"  --app APP          Only events of this app (name or UUID; repeatable).\n" +
			"                     Without it, every app in the workspace.\n" +
			"  --previews         Also events of the preview environments of the --app apps.\n" +
			"  --disabled         Create it switched off.\n" +
			"  --secret-file PATH Write the signing secret to a new file (mode 0600)\n" +
			"                     instead of printing it. An existing file is refused.\n\n" +
			"The signing secret (whsec_…) is handed over only now: it cannot be read\n" +
			"back. Without --secret-file it is printed once on stdout, which must be a\nterminal: in a pipe or CI log, --secret-file is required.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.create(cmd, args[0], f)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.url, "url", "", "Destination URL (http or https)")
	fl.StringSliceVar(&f.events, "events", nil, "Events to send, comma-separated, or all")
	fl.StringArrayVarP(&f.apps, "app", "a", nil, "Only events of this app (repeatable)")
	fl.BoolVar(&f.previews, "previews", false, "Also events of the apps' preview environments")
	fl.BoolVar(&f.disabled, "disabled", false, "Create it switched off")
	fl.StringVar(&f.secretFile, "secret-file", "", "Write the signing secret to this new file instead of printing it")
	return cmd
}

func (d webhooksDeps) create(cmd *cobra.Command, rawName string, f webhookCreateFlags) error {
	name := strings.TrimSpace(rawName)
	if name == "" {
		return exit.New(exit.CodeUsage, "the webhook name cannot be empty")
	}
	if !cmd.Flags().Changed("url") {
		return exit.New(exit.CodeUsage, "--url is required")
	}
	target, err := checkWebhookURL(f.url)
	if err != nil {
		return err
	}
	if !cmd.Flags().Changed("events") {
		return exit.New(exit.CodeUsage, "--events is required; e.g. --events deploy_ended, or --events all")
	}
	events, err := parseWebhookEvents(f.events)
	if err != nil {
		return err
	}
	if f.previews && len(f.apps) == 0 {
		return exit.New(exit.CodeUsage, "--previews applies to the apps given with --app; a webhook for every app already covers preview environments")
	}
	if cmd.Flags().Changed("secret-file") {
		if err := checkNewSecretFile("--secret-file", f.secretFile, "signing secret"); err != nil {
			return err
		}
	} else if !d.terminalOut(cmd.OutOrStdout()) {
		return exit.New(exit.CodeUsage, "stdout is not a terminal, so the signing secret would land in a pipe or log; pass --secret-file PATH to write it to a new file")
	}

	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	existing, err := client.ListWebhooks(ctx)
	if err != nil {
		return err
	}
	for _, w := range existing {
		if w.Name == name {
			return exit.New(exit.CodeUsage, fmt.Sprintf("a webhook named %q already exists in workspace %s", name, boundWorkspaceLabel(client)))
		}
	}
	req := api.CreateWebhookRequest{Name: name, URL: target, EventFilter: events, Enabled: !f.disabled, IncludeReviewApps: f.previews}
	var names map[string]string
	if len(f.apps) > 0 {
		apps, err := client.ListApps(ctx, api.ListAppsOptions{})
		if err != nil {
			return err
		}
		if req.AppUUIDs, err = resolveWebhookApps(ctx, client, apps, f.apps); err != nil {
			return err
		}
		names = appNamesIndex(apps)
	}

	var secretOut *oneTimeSecretFile
	if f.secretFile != "" {
		if secretOut, err = createSecretFile("--secret-file", f.secretFile); err != nil {
			return err
		}
		defer secretOut.discard()
	}
	w, err := client.CreateWebhook(ctx, req)
	if err != nil {
		if isTransportError(err) {
			return maybeDone(err, "created without its signing secret reaching you (delete it and create it again)", "lyngbak webhooks")
		}
		return err
	}
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	if w.Name == "" {
		w.Name = name
	}
	if w.Secret == "" {
		return exit.New(exit.CodeGeneral, fmt.Sprintf("lyngbak API returned an invalid response: no signing secret for webhook %s; delete it and create it again: lyngbak webhooks delete %s", w.Name, w.Name))
	}
	if secretOut != nil {
		if werr := secretOut.write(w.Secret.Reveal() + "\n"); werr != nil {
			return exit.Wrap(exit.CodeGeneral, fmt.Errorf("webhook %s was created, but its signing secret was not saved: %w; delete it and create it again: lyngbak webhooks delete %s", w.Name, werr, w.Name))
		}
	}
	state := "enabled"
	if !w.Enabled {
		state = "disabled"
	}
	fmt.Fprintf(out, "Created webhook %s → %s (events: %s; apps: %s; %s).\n", w.Name, dash(webhookURL(w.URL)), eventsLabel(w.EventFilter), webhookApps(*w, names), state)
	if secretOut != nil {
		fmt.Fprintf(out, "Signing secret written to %s (mode 0600).\n", f.secretFile)
		return nil
	}
	fmt.Fprintf(out, "Signing secret: %s\n", w.Secret.Reveal())
	fmt.Fprintln(errOut, "Store the signing secret now; it cannot be shown again. Pass --secret-file PATH to write it to a file instead.")
	return nil
}

type webhookUpdateFlags struct {
	url, name                              string
	events, apps                           []string
	allApps, previews, noPreviews, on, off bool
}

func (d webhooksDeps) newUpdateCmd() *cobra.Command {
	var f webhookUpdateFlags
	cmd := &cobra.Command{
		Use:   "update NAME [--url URL] [--events E1,E2|all] [--app APP]... [--all-apps] [--previews | --no-previews] [--enabled | --disabled] [--name NEW]",
		Short: "Change a webhook's URL, events, apps or state",
		Long: "Change a webhook's settings; only the flags given change, and the output\n" +
			"says what changed.\n\n" +
			webhookEventsHelp + "\n\n" +
			"--app replaces the apps the webhook is limited to; --all-apps widens it to\n" +
			"every app in the workspace.\n\n" +
			"The signing secret cannot be changed or read back: to rotate it, delete the\n" +
			"webhook and create it again.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.update(cmd, args[0], f)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.url, "url", "", "New destination URL")
	fl.StringSliceVar(&f.events, "events", nil, "Events to send, comma-separated, or all")
	fl.StringArrayVarP(&f.apps, "app", "a", nil, "Limit it to this app (repeatable; replaces the list)")
	fl.BoolVar(&f.allApps, "all-apps", false, "Send events of every app in the workspace")
	fl.BoolVar(&f.previews, "previews", false, "Also events of the apps' preview environments")
	fl.BoolVar(&f.noPreviews, "no-previews", false, "Not events of preview environments")
	fl.BoolVar(&f.on, "enabled", false, "Switch deliveries on")
	fl.BoolVar(&f.off, "disabled", false, "Switch deliveries off")
	fl.StringVar(&f.name, "name", "", "New name")
	return cmd
}

func (d webhooksDeps) update(cmd *cobra.Command, ident string, f webhookUpdateFlags) error {
	for _, pair := range []struct {
		a, b   bool
		fa, fb string
	}{
		{len(f.apps) > 0, f.allApps, "--app", "--all-apps"},
		{f.previews, f.noPreviews, "--previews", "--no-previews"},
		{f.on, f.off, "--enabled", "--disabled"},
	} {
		if pair.a && pair.b {
			return exit.New(exit.CodeUsage, pair.fa+" and "+pair.fb+" cannot be combined")
		}
	}
	changed := cmd.Flags().Changed
	if !changed("url") && !changed("events") && len(f.apps) == 0 && !f.allApps && !f.previews && !f.noPreviews && !f.on && !f.off && !changed("name") {
		return exit.New(exit.CodeUsage, "nothing to change; pass --url, --events, --app, --all-apps, --previews, --no-previews, --enabled, --disabled or --name")
	}
	var newURL, newName string
	var events []string
	var err error
	if changed("url") {
		if newURL, err = checkWebhookURL(f.url); err != nil {
			return err
		}
	}
	if changed("events") {
		if events, err = parseWebhookEvents(f.events); err != nil {
			return err
		}
	}
	if changed("name") {
		if newName = strings.TrimSpace(f.name); newName == "" {
			return exit.New(exit.CodeUsage, "--name cannot be empty")
		}
	}

	ctx, client, all, w, err := d.target(cmd, ident)
	if err != nil {
		return err
	}
	var req api.UpdateWebhookRequest
	var changes []string
	if newName != "" && newName != w.Name {
		for _, other := range all {
			if other.Name == newName {
				return exit.New(exit.CodeUsage, fmt.Sprintf("a webhook named %q already exists in workspace %s", newName, boundWorkspaceLabel(client)))
			}
		}
		req.Name = &newName
		changes = append(changes, fmt.Sprintf("name %q → %q", w.Name, newName))
	}
	if newURL != "" && newURL != w.URL {
		req.URL = &newURL
		changes = append(changes, fmt.Sprintf("url %s → %s", dash(webhookURL(w.URL)), webhookURL(newURL)))
	}
	current := slices.Clone(w.EventFilter)
	sort.Strings(current)
	if events != nil && !slices.Equal(events, current) {
		req.EventFilter = events
		changes = append(changes, fmt.Sprintf("events %s → %s", eventsLabel(current), eventsLabel(events)))
	}
	scope := slices.Clone(w.AppUUIDs)
	sort.Strings(scope)
	var apps []api.App
	if len(f.apps) > 0 || len(scope) > 0 {
		var listErr error
		if apps, listErr = client.ListApps(ctx, api.ListAppsOptions{}); listErr != nil && len(f.apps) > 0 {
			return listErr
		}
	}
	names := appNamesIndex(apps)
	switch {
	case len(f.apps) > 0:
		uuids, err := resolveWebhookApps(ctx, client, apps, f.apps)
		if err != nil {
			return err
		}
		if !slices.EqualFunc(uuids, scope, strings.EqualFold) {
			req.AppUUIDs = &uuids
			changes = append(changes, fmt.Sprintf("apps %s → %s", appsLabel(scope, names), appsLabel(uuids, names)))
			scope = uuids
		}
	case f.allApps && len(scope) > 0:
		none := []string{}
		req.AppUUIDs = &none
		changes = append(changes, fmt.Sprintf("apps %s → all", appsLabel(scope, names)))
		scope = nil
	}
	if (f.previews || f.noPreviews) && f.previews != w.IncludeReviewApps {
		if f.previews && len(scope) == 0 {
			return exit.New(exit.CodeUsage, "--previews applies to the apps given with --app; a webhook for every app already covers preview environments")
		}
		on := f.previews
		req.IncludeReviewApps = &on
		changes = append(changes, fmt.Sprintf("previews %s → %s", onOff(w.IncludeReviewApps), onOff(on)))
	}
	if (f.on || f.off) && f.on != w.Enabled {
		on := f.on
		req.Enabled = &on
		changes = append(changes, fmt.Sprintf("enabled %s → %s", yesNo(w.Enabled), yesNo(on)))
	}
	out := cmd.OutOrStdout()
	if req.Empty() {
		fmt.Fprintf(out, "Webhook %s already has these settings; nothing to change.\n", w.Name)
		return nil
	}
	if _, err := client.UpdateWebhook(ctx, w.UUID, req); err != nil {
		return maybeDone(err, "changed", "lyngbak webhooks get "+w.Name)
	}
	fmt.Fprintf(out, "Updated webhook %s: %s.\n", w.Name, strings.Join(changes, "; "))
	return nil
}

func (d webhooksDeps) newDeleteCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete NAME",
		Aliases: []string{"rm", "remove"},
		Short:   "Delete a webhook",
		Long: "Delete a webhook and its delivery history; no further events are sent to\n" +
			"its URL. Asks first; --yes skips the prompt (required without a terminal).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, client, _, w, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			if err := confirmDestructive(cmd, client, d.interactive, yes, destructive{
				verb: "delete", what: fmt.Sprintf("webhook %q", w.Name), prep: "sending to", target: dash(webhookURL(w.URL)),
				items: []string{"events: " + eventsLabel(w.EventFilter), "no further events are sent to its URL", "its delivery history is deleted with it"},
			}); err != nil {
				return err
			}
			if err := client.DeleteWebhook(ctx, w.UUID); err != nil {
				return maybeDone(err, "deleted", "lyngbak webhooks")
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted webhook %s.\n", w.Name)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Delete without asking")
	return cmd
}

func (d webhooksDeps) newTestCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "test NAME",
		Short: "Send a signed test event to a webhook",
		Long: "Send a signed \"ping\" event to the webhook's URL now and report what the\n" +
			"endpoint answered. It is signed like a real delivery, so it also checks your\n" +
			"signature verification. Its type, \"ping\", is not a subscribable event: an\n" +
			"endpoint that rejects unknown types fails the test. A disabled webhook can\n" +
			"be tested. Exits non-zero when the endpoint did not accept it.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, client, _, w, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			del, err := client.TestWebhook(ctx, w.UUID)
			if err != nil {
				return maybeDone(err, "sent", "lyngbak webhooks deliveries "+w.Name)
			}
			if !w.Enabled {
				fmt.Fprintf(cmd.ErrOrStderr(), "Webhook %s is disabled: real events are not sent until: lyngbak webhooks update %s --enabled\n", w.Name, w.Name)
			}
			switch del.Status {
			case "delivered":
				fmt.Fprintf(cmd.OutOrStdout(), "Test event delivered to %s (%s).\n", dash(webhookURL(w.URL)), responseLabel(del.ResponseCode))
				return nil
			case "failed":
				msg := fmt.Sprintf("test event to %s failed (%s)", dash(webhookURL(w.URL)), responseLabel(del.ResponseCode))
				if m := deliveryMessage(del.Message, 120); m != "" {
					msg += ": " + m
				}
				return exit.New(exit.CodeGeneral, msg)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Test event to %s is %s; check with: lyngbak webhooks deliveries %s\n", dash(webhookURL(w.URL)), dash(del.Status), w.Name)
			return nil
		},
	}
}

func responseLabel(code api.FlexInt) string {
	if !code.Valid {
		return "no response"
	}
	return fmt.Sprintf("HTTP %d", code.Value)
}

var (
	htmlBlockPattern = regexp.MustCompile(`(?is)<script\b.*?</script\s*>|<style\b.*?</style\s*>|<!--.*?-->`)
	htmlTagPattern   = regexp.MustCompile(`<[^>]*>`)
)

func deliveryMessage(s string, n int) string {
	s = htmlBlockPattern.ReplaceAllString(s, " ")
	s = html.UnescapeString(htmlTagPattern.ReplaceAllString(s, " "))
	return truncateRunes(strings.Join(strings.Fields(s), " "), n)
}

func (d webhooksDeps) newDeliveriesCmd() *cobra.Command {
	list := func(cmd *cobra.Command, args []string) error {
		return d.deliveries(cmd, args[0])
	}
	cmd := withJSON(&cobra.Command{
		Use:     "deliveries NAME",
		Aliases: []string{"delivery"},
		Short:   "List a webhook's recent deliveries, or retry one",
		Long: "List the webhook's recent deliveries, newest first: one row per event,\n" +
			"updated across automatic retries. Only the last 50 events are kept.\n\n" +
			"Retry one with: lyngbak webhooks deliveries retry NAME ID",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE:          list,
	})
	cmd.AddCommand(withJSON(&cobra.Command{
		Use:           "list NAME",
		Aliases:       []string{"ls"},
		Short:         "List a webhook's recent deliveries",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE:          list,
	}), &cobra.Command{
		Use:   "retry NAME ID",
		Short: "Send a delivery again",
		Long: "Queue a delivery's stored payload to be sent again. The event id is reused,\n" +
			"so a consumer that deduplicates on it treats it as the same event. A\n" +
			"disabled webhook cannot retry.\n\n" +
			"ID is a full delivery UUID or a unique prefix of at least 8 characters, as\n" +
			"shown by `lyngbak webhooks deliveries NAME`.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.retry(cmd, args[0], args[1])
		},
	})
	return cmd
}

func (d webhooksDeps) deliveries(cmd *cobra.Command, ident string) error {
	ctx, client, _, w, err := d.target(cmd, ident)
	if err != nil {
		return err
	}
	ds, err := client.ListWebhookDeliveries(ctx, w.UUID)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, ds)
	}
	out := cmd.OutOrStdout()
	if len(ds) == 0 {
		fmt.Fprintf(out, "No deliveries for webhook %s yet; send a test event with: lyngbak webhooks test %s\n", w.Name, w.Name)
		return nil
	}
	n := distinctPrefixLen(ds)
	tbl := output.NewTable([]string{"id", "event", "status", "response", "attempts", "last attempt", "message"})
	for _, del := range ds {
		tbl.Row(del.UUID[:min(n, len(del.UUID))], dash(del.EventType), dash(del.Status), responseLabel(del.ResponseCode),
			fmt.Sprint(del.Attempts), formatTimestamp(del.LastAttemptAt), dash(deliveryMessage(del.Message, 60)))
	}
	return tbl.Render(out)
}

// UUIDv7 delivery IDs created within about a minute share their first 8
// characters, so the list widens the column until every ID is distinct.
func distinctPrefixLen(ds []api.WebhookDelivery) int {
	longest := 0
	for _, del := range ds {
		longest = max(longest, len(del.UUID))
	}
	for n := minDeploymentPrefix; n < longest; n++ {
		seen := map[string]bool{}
		distinct := true
		for _, del := range ds {
			p := strings.ToLower(del.UUID[:min(n, len(del.UUID))])
			if seen[p] {
				distinct = false
				break
			}
			seen[p] = true
		}
		if distinct {
			return n
		}
	}
	return longest
}

func (d webhooksDeps) retry(cmd *cobra.Command, ident, id string) error {
	id = strings.TrimSpace(id)
	if len(id) < minDeploymentPrefix {
		return exit.New(exit.CodeUsage, fmt.Sprintf("delivery ID %q is too short; give the full UUID or at least %d characters", id, minDeploymentPrefix))
	}
	ctx, client, _, w, err := d.target(cmd, ident)
	if err != nil {
		return err
	}
	ds, err := client.ListWebhookDeliveries(ctx, w.UUID)
	if err != nil {
		return err
	}
	var hits []api.WebhookDelivery
	for _, del := range ds {
		if strings.HasPrefix(strings.ToLower(del.UUID), strings.ToLower(id)) {
			hits = append(hits, del)
		}
	}
	switch len(hits) {
	case 0:
		return exit.New(exit.CodeNotFound, fmt.Sprintf("no delivery of webhook %s has an ID starting with %q; list them with: lyngbak webhooks deliveries %s", w.Name, id, w.Name))
	case 1:
	default:
		ids := make([]string, len(hits))
		for i, h := range hits {
			ids[i] = h.UUID
		}
		return exit.New(exit.CodeUsage, fmt.Sprintf("delivery ID %q is ambiguous; it matches %s; give more characters", id, strings.Join(ids, ", ")))
	}
	del := hits[0]
	if _, err := client.RetryWebhookDelivery(ctx, w.UUID, del.UUID); err != nil {
		return maybeDone(err, "queued", "lyngbak webhooks deliveries "+w.Name)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Queued delivery %s (%s) to be sent again; check the outcome with: lyngbak webhooks deliveries %s\n", del.UUID, dash(del.EventType), w.Name)
	return nil
}
