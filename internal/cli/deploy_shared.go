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
	"path/filepath"
	"strings"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/locallink"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/sshkeys"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/target"
)

// appSelector carries the flags that pick a target app for link/deploy.
type appSelector struct {
	app       string // --app or positional
	project   string // --project (disambiguation)
	workspace string // --workspace, replaced by the bound workspace once bound
	// workspaceFlag keeps the --workspace value after workspace is
	// replaced, to name the override when it conflicts with .lyngbak.yaml.
	workspaceFlag string
	remote        string // --remote (git remote name; default "lyngbak")
	// verifyRemoteCompute refuses a remote-inferred app whose compute differs
	// from the remote's. Commands that act on the app set it; link does not,
	// because rewriting a stale remote is its job.
	verifyRemoteCompute bool
	// tolerateBrokenLink treats an unusable .lyngbak.yaml as no link; link
	// sets it so it can rewrite the file.
	tolerateBrokenLink bool
}

const defaultRemote = "lyngbak"

// keyOptions controls SSH-key selection/registration.
type keyOptions struct {
	sshKeyPath string // --ssh-key (use this specific key)
	assumeYes  bool   // --yes (auto-confirm key generation)
}

// resolveTargetApp resolves the target app via the precedence chain:
// flag/positional → $LYNGBAK_APP → the directory's .lyngbak.yaml (by UUID) →
// inferred from the existing git remote → interactive picker. Remote
// inference sits at the auto-select layer, so an explicit flag/env and
// the link always win.
func resolveTargetApp(ctx context.Context, client *api.Client, git localgit.Git, sel appSelector, errOut io.Writer) (*api.App, error) {
	var remoteCompute string // set when the app is inferred from the git remote
	var linkPath string
	var link *locallink.Link
	ident, layer, err := target.ResolveLayer(ctx, target.Spec{
		FlagValue:  sel.app,
		EnvVarName: "LYNGBAK_APP",
		Noun:       "app",
		FlagName:   "--app",
		PromptText: "Select an app:",
		Prompt:     stdinPicker,
		ProjectLocal: func(context.Context) (string, bool, error) {
			path, l, err := findLink()
			var broken *locallink.BrokenError
			if err != nil && sel.tolerateBrokenLink && errors.As(err, &broken) {
				return "", false, nil
			}
			if err != nil || l == nil {
				return "", false, err
			}
			linkPath, link = path, l
			return l.AppID, true, nil
		},
		AutoSelect: func(ctx context.Context) (string, bool, error) {
			url, err := git.RemoteURL(ctx, sel.remote)
			if err != nil {
				return "", false, err
			}
			if compute, name, ok := remoteParts(url); ok {
				remoteCompute = compute
				return name, true, nil
			}
			return "", false, nil
		},
		ListChoices: func(ctx context.Context) ([]target.Choice, error) {
			apps, err := client.ListApps(ctx, api.ListAppsOptions{WorkspaceID: sel.workspace})
			if err != nil {
				return nil, err
			}
			return appChoices(ctx, client, apps), nil
		},
	})
	if err != nil {
		return nil, err
	}
	if layer == target.LayerProjectLocal {
		return linkedApp(ctx, client, linkPath, link, sel.workspaceFlag)
	}
	app, err := resolveApp(ctx, client, ident, sel.project, sel.workspace, errOut)
	if err != nil {
		return nil, err
	}
	// Names are matched across the whole workspace, so a stale remote (or a
	// different workspace) could resolve to another app with the same name.
	// Usage Billing apps have no compute to compare.
	if sel.verifyRemoteCompute && remoteCompute != "" && app.Compute != nil && app.Compute.Name != "" && app.Compute.Name != remoteCompute {
		return nil, exit.New(exit.CodeUsage, fmt.Sprintf(
			"git remote %q points at %s/%s, but the app named %s runs on compute %s; pass the app explicitly, or re-link with lyngbak link",
			sel.remote, remoteCompute, app.Name, app.Name, app.Compute.Name))
	}
	return app, nil
}

// appChoices labels apps for the picker; a name held by several projects
// is labelled "name (project)", which costs one GET /projects.
func appChoices(ctx context.Context, client *api.Client, apps []api.App) []target.Choice {
	seen := map[string]int{}
	for _, a := range apps {
		seen[a.Name]++
	}
	var names map[string]string
	choices := make([]target.Choice, 0, len(apps))
	for _, a := range apps {
		label := a.Name
		if seen[a.Name] > 1 {
			if names == nil {
				names = projectNames(ctx, client)
			}
			p := names[strings.ToLower(a.ProjectID)]
			if p == "" {
				p = a.ProjectID
			}
			label += " (" + p + ")"
		}
		choices = append(choices, target.Choice{ID: a.UUID, Label: label})
	}
	return choices
}

// resolveApp turns an app identifier (UUID or name) into the full App,
// including .Region and .Compute. A UUID is fetched directly. A name is
// matched in the explicit project (--project, then $LYNGBAK_PROJECT) or,
// without one, across the workspace; when several projects hold that name,
// the default project's app wins, otherwise the projects are named in the
// refusal. List items carry the same fields as GET /apps/{uuid}, so the match is returned without a second
// request.
func resolveApp(ctx context.Context, client *api.Client, ident, projectFlag, workspaceFlag string, errOut io.Writer) (*api.App, error) {
	ident = strings.TrimSpace(ident)
	if ident == "" {
		return nil, exit.New(exit.CodeUsage, "no app specified; pass an app name or --app")
	}
	workspace := strings.TrimSpace(workspaceFlag)
	if uuidPattern.MatchString(ident) {
		return client.GetAppInWorkspace(ctx, ident, workspace)
	}
	explicit := explicitProject(projectFlag)
	projectID := ""
	if explicit != "" {
		pid, err := resolveProjectIdent(ctx, client, explicit, workspace)
		if err != nil {
			return nil, err
		}
		projectID = pid
	}
	apps, err := client.ListApps(ctx, api.ListAppsOptions{ProjectID: projectID, WorkspaceID: workspace})
	if err != nil {
		return nil, err
	}
	var matches []api.App
	for _, a := range apps {
		if a.Name == ident {
			matches = append(matches, a)
		}
	}
	switch len(matches) {
	case 0:
		if explicit != "" {
			return nil, exit.New(exit.CodeNotFound, "app "+ident+" not found in project "+explicit)
		}
		return nil, exit.New(exit.CodeNotFound, "app "+ident+" not found")
	case 1:
		app := matches[0]
		return &app, nil
	}
	if explicit != "" {
		return nil, exit.New(exit.CodeUsage, "app "+ident+" matches multiple apps in project "+explicit)
	}
	ps, err := client.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	names := map[string]string{}
	for _, p := range ps {
		names[strings.ToLower(p.UUID)] = p.Name
	}
	projectOf := func(a api.App) string {
		if n := names[strings.ToLower(a.ProjectID)]; n != "" {
			return n
		}
		return a.ProjectID
	}
	if def, ok := defaultProject(client, ps, errOut); ok {
		var inDefault []api.App
		var elsewhere []string
		for _, a := range matches {
			if strings.EqualFold(a.ProjectID, def.UUID) {
				inDefault = append(inDefault, a)
			} else {
				elsewhere = append(elsewhere, projectOf(a))
			}
		}
		if len(inDefault) == 1 {
			fmt.Fprintf(errOut, "%s also exists in %s; using the default project %s\n", ident, strings.Join(elsewhere, ", "), def.Name)
			return &inDefault[0], nil
		}
	}
	where := make([]string, 0, len(matches))
	for _, a := range matches {
		where = append(where, projectOf(a))
	}
	return nil, exit.New(exit.CodeUsage, fmt.Sprintf("app %s exists in %s; pass --project", ident, strings.Join(where, ", ")))
}

// remoteURL returns the API-reported deployment_config.ssh_url of an app.
// It is used only when it is a Lyngbak remote for this app: it is written
// into `git remote` and pushed to, and deploy later infers the app from it
// via appNameFromRemote.
func remoteURL(app *api.App) (string, error) {
	if u := app.SSHURL(); u != "" && strings.HasPrefix(u, "git@") {
		if name, ok := appNameFromRemote(u); ok && name == app.Name {
			return u, nil
		}
	}
	return "", exit.New(exit.CodeGeneral, "Lyngbak reports no git push remote for app "+app.Name+"; check its deploy method with: lyngbak apps get "+app.Name)
}

// appNameFromRemote extracts the app name from a Lyngbak SSH remote URL
// (git@ssh.<region>.<domain>:<compute>/<app>.git, the shape of ssh_url).
// Returns ok=false for any URL that
// isn't a Lyngbak remote.
func appNameFromRemote(url string) (string, bool) {
	_, name, ok := remoteParts(url)
	return name, ok
}

// remoteParts splits a Lyngbak SSH remote (git@ssh.<region>.<domain>:
// <compute>/<app>.git) into its compute and app name.
func remoteParts(url string) (compute, name string, ok bool) {
	url = strings.TrimSpace(url)
	host, path, found := strings.Cut(strings.TrimPrefix(url, "git@"), ":")
	if !found || !strings.HasPrefix(url, "git@ssh.") || strings.Count(host, ".") < 3 {
		return "", "", false
	}
	slash := strings.LastIndex(path, "/")
	if slash < 0 || slash == len(path)-1 {
		return "", "", false
	}
	name = strings.TrimSuffix(path[slash+1:], ".git")
	if name == "" {
		return "", "", false
	}
	return path[:slash], name, true
}

// ensureSSHKey guarantees the user has at least one local SSH key
// registered with Lyngbak so `git push` authenticates. It prompts ONLY when
// no local key is registered yet:
//   - any local key already registered → silent no-op (push will use it);
//   - --ssh-key PATH → register that specific key if absent;
//   - 0 local keys → offer to generate (never silently);
//   - 1 local key → register it;
//   - many → pick which to register (interactive; non-TTY → --ssh-key).
//
// Only public keys are read/registered; the private key never leaves the
// machine.
func ensureSSHKey(ctx context.Context, client *api.Client, src sshkeys.Source, opt keyOptions, in io.Reader, errOut io.Writer) error {
	registered, err := client.ListSSHKeys(ctx)
	if err != nil {
		return err
	}

	// Explicit override: register exactly this key if it isn't already.
	if path := strings.TrimSpace(opt.sshKeyPath); path != "" {
		k, err := readPubKey(path)
		if err != nil {
			return err
		}
		return registerKeyIfAbsent(ctx, client, k, registered, errOut)
	}

	dir, err := sshkeys.DefaultDir()
	if err != nil {
		return err
	}
	local, err := src.Discover(dir)
	if err != nil {
		return err
	}

	// Coverage check: if any local key is already registered, we're done:
	// the push will use it. No prompt, no POST.
	for _, lk := range local {
		if isRegistered(lk, registered) {
			return nil
		}
	}

	// No local key is registered yet; register one.
	switch len(local) {
	case 0:
		k, err := generateKey(ctx, src, dir, opt.assumeYes, in, errOut)
		if err != nil {
			return err
		}
		return registerKey(ctx, client, k, errOut)
	case 1:
		return registerKey(ctx, client, local[0], errOut)
	default:
		if !isTTY(in) {
			return exit.New(exit.CodeUsage,
				fmt.Sprintf("%d SSH keys found in %s and none is registered with Lyngbak; pass --ssh-key PATH to choose one", len(local), dir))
		}
		choices := make([]target.Choice, 0, len(local))
		for _, k := range local {
			choices = append(choices, target.Choice{ID: k.Path, Label: keyLabel(k)})
		}
		path, err := selectFromList("Select an SSH key to register with Lyngbak:", choices, in, errOut)
		if err != nil {
			return err
		}
		for _, k := range local {
			if k.Path == path {
				return registerKey(ctx, client, k, errOut)
			}
		}
		return exit.New(exit.CodeGeneral, "selected key not found")
	}
}

func isRegistered(k sshkeys.PubKey, registered []api.SSHKey) bool {
	for _, rk := range registered {
		if sshkeys.SameKey(k, sshkeys.Parse(rk.PublicKey, "")) {
			return true
		}
	}
	return false
}

func registerKey(ctx context.Context, client *api.Client, k sshkeys.PubKey, errOut io.Writer) error {
	if _, err := client.AddSSHKey(ctx, k.Content); err != nil {
		return err
	}
	fmt.Fprintf(errOut, "Registered SSH key %s with Lyngbak.\n", keyLabel(k))
	return nil
}

func registerKeyIfAbsent(ctx context.Context, client *api.Client, k sshkeys.PubKey, registered []api.SSHKey, errOut io.Writer) error {
	if isRegistered(k, registered) {
		return nil
	}
	return registerKey(ctx, client, k, errOut)
}

func readPubKey(path string) (sshkeys.PubKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return sshkeys.PubKey{}, exit.Wrap(exit.CodeUsage, fmt.Errorf("read --ssh-key %s: %w", path, err))
	}
	k := sshkeys.Parse(string(data), path)
	if k.Type == "" || k.Body == "" {
		return sshkeys.PubKey{}, exit.New(exit.CodeUsage, "not a valid SSH public key: "+path)
	}
	return k, nil
}

// generateKey offers to create an ed25519 key when none exists. It never
// generates silently: requires --yes or an interactive confirmation.
func generateKey(ctx context.Context, src sshkeys.Source, dir string, assumeYes bool, in io.Reader, errOut io.Writer) (sshkeys.PubKey, error) {
	if !assumeYes {
		if !isTTY(in) {
			return sshkeys.PubKey{}, exit.New(exit.CodeUsage,
				"no SSH key found in "+dir+"; generate one with: ssh-keygen -t ed25519   (or pass --ssh-key PATH)")
		}
		ok, err := confirm("No SSH key found. Generate an ed25519 key now?", true, in, errOut)
		if err != nil {
			return sshkeys.PubKey{}, err
		}
		if !ok {
			return sshkeys.PubKey{}, exit.New(exit.CodeCancelled, "no SSH key; generate one with: ssh-keygen -t ed25519")
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return sshkeys.PubKey{}, exit.Wrap(exit.CodeGeneral, fmt.Errorf("create %s: %w", dir, err))
	}
	path := filepath.Join(dir, "id_ed25519")
	fmt.Fprintf(errOut, "Generating SSH key at %s (ed25519, no passphrase)...\n", path)
	return src.Generate(ctx, path)
}

// keyLabel renders a public key for prompts/notices (name + type + comment,
// never the full body).
func keyLabel(k sshkeys.PubKey) string {
	name := filepath.Base(k.Path)
	if name == "." || name == "" {
		name = k.Type
	}
	label := fmt.Sprintf("%s (%s", name, k.Type)
	if k.Comment != "" {
		label += " " + k.Comment
	}
	return label + ")"
}

// ensureRemote sets the named git remote to url, reusing it if it already
// matches and updating it (with a notice) if it differs.
func ensureRemote(ctx context.Context, git localgit.Git, name, url string, errOut io.Writer) error {
	cur, err := git.RemoteURL(ctx, name)
	if err != nil {
		return err
	}
	switch {
	case cur == "":
		if err := git.SetRemoteURL(ctx, name, url); err != nil {
			return err
		}
		fmt.Fprintf(errOut, "Added git remote %q → %s\n", name, url)
	case cur == url:
		// already correct; caller decides messaging
	default:
		if err := git.SetRemoteURL(ctx, name, url); err != nil {
			return err
		}
		fmt.Fprintf(errOut, "Updated git remote %q (was %s)\n", name, cur)
	}
	return nil
}
