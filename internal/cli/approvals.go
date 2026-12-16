// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

func newApprovalsCmd() *cobra.Command {
	return newApprovalsCmdWith(func(t string) *api.Client { return api.NewClient(t) })
}

func newApprovalsCmdWith(newClient clientFactory) *cobra.Command {
	var workspace string
	var reveal bool
	cmd := &cobra.Command{
		Use:     "approvals",
		Aliases: []string{"approval"},
		Short:   "Follow a purchase waiting for a billing holder's approval",
		Long: "A purchase that would take you past your spend budget in a workspace is\n" +
			"not made: a workspace billing holder is asked to approve it, and the\n" +
			"command prints the approval's UUID. Once approved, the purchase runs on\n" +
			"its own; running the command again does not buy it twice.",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	cmd.PersistentFlags().StringVarP(&workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	get := withJSON(&cobra.Command{
		Use:   "get UUID",
		Short: "Show whether a purchase was approved, and how it ran",
		Long: "Show what a purchase buys, its price, whether it was approved and how it ran.\n" +
			"-o json adds what the purchase answered, with passwords, keys and connection\n" +
			"URLs masked unless --reveal.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, client, _, err := openSession(cmd, newClient, appSelector{workspace: workspace})
			if err != nil {
				return err
			}
			a, err := client.GetApproval(ctx, strings.TrimSpace(args[0]))
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, approvalForJSON(*a, reveal))
			}
			printApproval(cmd.OutOrStdout(), *a)
			return nil
		},
	})
	get.Flags().BoolVar(&reveal, "reveal", false, "With -o json, show the passwords, keys and connection URLs the purchase answered")
	cmd.AddCommand(get, newApprovalsListCmd(newClient, &workspace))
	return cmd
}

var approvalStatuses = []string{"pending", "approved", "rejected", "expired", "withdrawn"}

func newApprovalsListCmd(newClient clientFactory, workspace *string) *cobra.Command {
	var status string
	var limit, page int
	cmd := withJSON(&cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List the approvals your purchases asked for in this workspace",
		Long: "List the approvals this login's purchases asked for in the workspace, newest\n" +
			"first: what each buys, its price and status. --status shows only one status\n" +
			"(" + strings.Join(approvalStatuses, ", ") + "); pending means still waiting and not expired.\n" +
			"--limit sets how many per page (at most 100), --page which page.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if status != "" && !slices.Contains(approvalStatuses, status) {
				return exit.New(exit.CodeUsage, fmt.Sprintf("invalid --status %q; must be one of %s", status, strings.Join(approvalStatuses, ", ")))
			}
			if err := checkPage(page, limit); err != nil {
				return err
			}
			ctx, client, _, err := openSession(cmd, newClient, appSelector{workspace: *workspace})
			if err != nil {
				return err
			}
			p, err := client.ListApprovals(ctx, status, page, limit)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				for i, a := range p.Approvals {
					p.Approvals[i] = approvalForJSON(a, false)
				}
				return printJSON(cmd, nonNil(p.Approvals))
			}
			out := cmd.OutOrStdout()
			if len(p.Approvals) == 0 {
				fmt.Fprintln(out, "No approvals here.")
				return nil
			}
			tbl := output.NewTable([]string{"uuid", "buys", "price", "status", "when"})
			for _, a := range p.Approvals {
				tbl.Row(a.UUID, dash(truncateRunes(a.Description, 40)), formatCents(a.AmountCents), a.Status, approvalWhen(a))
			}
			if err := tbl.Render(out); err != nil {
				return err
			}
			printNextPage(cmd, "approvals", p.Pagination, len(p.Approvals), "lyngbak approvals list"+statusFlag(status))
			return nil
		},
	})
	cmd.Flags().StringVar(&status, "status", "", "Only approvals in this status")
	cmd.Flags().IntVarP(&limit, "limit", "n", 20, "Approvals per page, 1-100")
	cmd.Flags().IntVar(&page, "page", 1, "Page number")
	return cmd
}

func approvalWhen(a api.Approval) string {
	if a.DecidedAt != "" {
		return "decided " + formatTimestamp(a.DecidedAt)
	}
	if a.Status == "pending" {
		return "expires " + formatTimestamp(a.ExpiresAt)
	}
	return "-"
}

func statusFlag(status string) string {
	if status == "" {
		return ""
	}
	return " --status " + status
}

func printApproval(w io.Writer, a api.Approval) {
	row := func(k, v string) { fmt.Fprintf(w, "%-9s %s\n", k+":", v) }
	row("UUID", a.UUID)
	row("Buys", a.Description)
	row("Price", formatCents(a.AmountCents))
	row("Status", a.Status)
	if a.Status == "pending" {
		row("Expires", formatTimestamp(a.ExpiresAt))
	}
	if a.DecidedAt != "" {
		row("Decided", formatTimestamp(a.DecidedAt))
	}
	switch {
	case a.ResultStatus != nil:
		row("Result", fmt.Sprintf("HTTP %d", *a.ResultStatus))
	case a.Status == "approved":
		row("Result", "still running")
	}
	if a.OrderUUID != "" {
		row("Order", a.OrderUUID)
	}
	if a.ResultNote != "" {
		row("Note", a.ResultNote)
	}
}

func approvalForJSON(a api.Approval, reveal bool) api.Approval {
	if reveal || len(a.ResultBody) == 0 {
		return a
	}
	dec := json.NewDecoder(bytes.NewReader(a.ResultBody))
	dec.UseNumber()
	var body any
	if dec.Decode(&body) != nil {
		a.ResultBody = nil
		return a
	}
	masked, err := json.Marshal(maskResult(body, "", passwordsIn(body)))
	if err != nil {
		masked = nil
	}
	a.ResultBody = masked
	return a
}

func passwordsIn(v any) []string {
	var found []string
	switch v := v.(type) {
	case map[string]any:
		for k, child := range v {
			if s, ok := child.(string); ok && s != "" && strings.Contains(strings.ToLower(k), "password") {
				found = append(found, s)
			}
			found = append(found, passwordsIn(child)...)
		}
	case []any:
		for _, child := range v {
			found = append(found, passwordsIn(child)...)
		}
	}
	return found
}

func maskResult(v any, name string, passwords []string) any {
	switch v := v.(type) {
	case map[string]any:
		for k, child := range v {
			v[k] = maskResult(child, k, passwords)
		}
	case []any:
		for i, child := range v {
			v[i] = maskResult(child, name, passwords)
		}
	case string:
		if name != "key" && secretSettingPattern.MatchString(name) {
			return hideValue(v, false)
		}
		v = maskSecret(v, "")
		for _, p := range passwords {
			v = maskSecret(v, p)
		}
		return v
	}
	return v
}
