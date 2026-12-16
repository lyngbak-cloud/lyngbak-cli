// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

func (d billingDeps) newOrdersCmd() *cobra.Command {
	var limit, page int
	cmd := withJSON(&cobra.Command{
		Use:   "orders",
		Short: "List the orders you placed in this workspace",
		Long: "List the orders you placed in the workspace, newest first: what each bought,\n" +
			"its price and status, and the checkout link while one waits for payment.\n" +
			"Orders other members placed are not listed. --limit sets how many per page\n" +
			"(at most 100), --page which page.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := checkPage(page, limit); err != nil {
				return err
			}
			ctx, client, err := d.session(cmd)
			if err != nil {
				return err
			}
			p, err := client.ListOrders(ctx, page, limit)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, nonNil(p.Orders))
			}
			out := cmd.OutOrStdout()
			if len(p.Orders) == 0 {
				fmt.Fprintln(out, "You have placed no orders in this workspace.")
				return nil
			}
			tbl := output.NewTable([]string{"uuid", "name", "price", "status", "created"})
			for _, o := range p.Orders {
				tbl.Row(o.UUID, dash(truncateRunes(o.Name, 40)), formatCents(o.PriceInCents), o.Status, formatTimestamp(o.CreatedAt))
			}
			if err := tbl.Render(out); err != nil {
				return err
			}
			for _, o := range p.Orders {
				if o.CheckoutURL != "" {
					fmt.Fprintf(out, "Pay %s at %s\n", o.UUID, o.CheckoutURL)
				}
			}
			printNextPage(cmd, "orders", p.Pagination, len(p.Orders), "lyngbak billing orders")
			return nil
		},
	})
	cmd.Flags().IntVarP(&limit, "limit", "n", 20, "Orders per page, 1-100")
	cmd.Flags().IntVar(&page, "page", 1, "Page number")
	return cmd
}

func (d billingDeps) newBudgetCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:   "budget",
		Short: "Show what you may still buy, and what Usage Billing has left",
		Long: "Show how much more this login may add to the workspace's monthly bill: the\n" +
			"level that leaves the least (the workspace's limit for its members' tools, your\n" +
			"member budget, or this token's own), what is committed against it and what is\n" +
			"left. Also shows what the workspace's Usage Billing has spent this cycle and\n" +
			"what is left under its spend limit, which a member without billing access\n" +
			"cannot read through: lyngbak billing usage.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, client, err := d.session(cmd)
			if err != nil {
				return err
			}
			b, err := client.GetBudget(ctx)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, b)
			}
			printBudget(cmd, b)
			return nil
		},
	})
}

func printBudget(cmd *cobra.Command, b *api.Budget) {
	w := cmd.OutOrStdout()
	row := func(k, v string) { fmt.Fprintf(w, "%-13s %s\n", k+":", v) }
	row("Level", b.Level)
	row("Limit", centsOrNone(b.LimitCents, "none"))
	row("Committed", formatCents(b.CommittedCents)+" a month")
	row("Left", centsOrNone(b.RemainingCents, "no limit"))
	if b.Usage == nil {
		row("Usage", "nothing on Usage Billing in this workspace")
		return
	}
	row("Usage", formatCents(b.Usage.SpentCents)+" this cycle, to "+dash(shortDate(b.Usage.CycleEnd)))
	row("Spend limit", centsOrNone(b.Usage.SpendLimitCents, "none"))
	row("Usage left", centsOrNone(b.Usage.RemainingCents, "no limit"))
}

func centsOrNone(cents *int, none string) string {
	if cents == nil {
		return none
	}
	return formatCents(*cents)
}

func checkPage(page, limit int) error {
	if limit < 1 || limit > 100 {
		return exit.New(exit.CodeUsage, fmt.Sprintf("invalid --limit %d; must be from 1 to 100", limit))
	}
	if page < 1 {
		return exit.New(exit.CodeUsage, fmt.Sprintf("invalid --page %d; must be 1 or more", page))
	}
	return nil
}

// printNextPage tells stderr where the next page is, when there is one.
func printNextPage(cmd *cobra.Command, what string, p api.Page, shown int, command string) {
	first := (p.Page-1)*p.Limit + 1
	last := first + shown - 1
	if last < p.Total {
		fmt.Fprintf(cmd.ErrOrStderr(), "Showing %s %d–%d of %d; next page: %s --page %d --limit %d\n",
			what, first, last, p.Total, command, p.Page+1, p.Limit)
	}
}
