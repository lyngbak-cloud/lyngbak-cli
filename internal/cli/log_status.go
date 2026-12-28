// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

var logTestDelays = []time.Duration{time.Second, 2 * time.Second, 3 * time.Second, 4 * time.Second, 5 * time.Second, 5 * time.Second, 5 * time.Second, 4 * time.Second}

var logTestWait = 30 * time.Second

var logStateLabels = map[string]string{
	"never_delivered": "nothing sent yet",
	"backlog":         "lines waiting",
	"refused":         "some lines refused",
	"expired":         "failing, losing lines",
	"not_sending":     "not sending",
}

func logStateLabel(state string) string {
	if label, ok := logStateLabels[state]; ok {
		return label
	}
	return logPlainText(state)
}

func logPlainText(s string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r):
			return ' '
		case unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s)), " ")
}

func logDeliveryState(r api.LogReceiver) string {
	if r.State == "" {
		return logReceiverState(r)
	}
	return logStateLabel(r.State)
}

func logErrorText(e *api.LogReceiverError) string {
	if e == nil {
		return ""
	}
	text := logPlainText(e.Class)
	if e.Status != nil {
		text += fmt.Sprintf(", HTTP %d", *e.Status)
	}
	return strings.TrimPrefix(text+": "+logPlainText(e.Message), ": ")
}

func logSince(d api.LogReceiverDelivery) string {
	text := logStateLabel(d.State)
	if d.FailingSince != "" {
		text += " since " + formatTimestamp(d.FailingSince)
	}
	return text
}

func printLogDelivery(row func(k, v string), r api.LogReceiver) {
	if d := r.Status.Value; d != nil {
		row("Last delivery", formatTimestamp(d.LastDeliveryAt))
		lastError := logErrorText(d.LastError)
		if lastError != "" && d.LastError.At != "" {
			lastError = formatTimestamp(d.LastError.At) + " " + lastError
		}
		row("Last error", dash(lastError))
		waiting := "nothing"
		if d.BacklogBytes > 0 {
			waiting = humanBytes(d.BacklogBytes)
			if d.BacklogOldestAt != "" {
				waiting += ", oldest from " + formatTimestamp(d.BacklogOldestAt)
			}
			if d.FirstLinesExpireAt != "" {
				waiting += ", deleted from " + formatTimestamp(d.FirstLinesExpireAt) + " on unless delivered"
			}
		}
		row("Waiting", waiting)
		n := d.Last24Hours
		row("Last 24 hours", fmt.Sprintf("%d delivered, %d refused, %d expired, %d over the limit", n.Delivered, n.Refused, n.Expired, n.OverLimit))
		row("Reported", formatTimestamp(d.ReportedAt))
		if len(d.Regions) > 1 {
			for _, region := range d.Regions {
				text := logPlainText(region.Region) + ": " + logSince(region)
				if reason := logErrorText(region.LastError); reason != "" {
					text += "; last error: " + reason
				}
				row("Region", text)
			}
		}
	}
	if r.Test.IsZero() {
		return
	}
	t := r.Test.Value
	if t == nil {
		row("Last test", "-")
		return
	}
	state := logPlainText(t.State)
	if state == "not_tried" {
		state = "not tried"
	}
	text := formatTimestamp(t.SentAt) + " " + state
	if t.Outdated {
		text += ", with earlier settings"
	}
	row("Last test", text)
	for _, region := range t.Regions {
		row("", logTestRegion(region))
	}
}

func logTestRegion(r api.LogReceiverTestRegion) string {
	state := logPlainText(r.State)
	if logTestNotTried(r) {
		state = "not tried"
	}
	text := logPlainText(r.Region) + ": " + state
	if reason := logErrorText(r.Error); reason != "" {
		text += ": " + reason
	}
	return text
}

func reportLogTest(ctx context.Context, cmd *cobra.Command, client *api.Client, r api.LogReceiver, sent *api.LogReceiverTest) error {
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	regions := dash(logPlainText(strings.Join(sent.Regions, ", ")))
	sentAt, err := time.Parse(time.RFC3339, sent.SentAt)
	if err != nil {
		fmt.Fprintf(out, "Test event for %s is on its way from %s. This Lyngbak API does not report whether it arrived; look for \"Lyngbak test event\" in the receiver.\n", r.Name, regions)
		return nil
	}
	fmt.Fprintf(errOut, "Test event for %s is on its way from %s; waiting for the answer...\n", r.Name, regions)
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	result, err := awaitLogTest(ctx, client, r, sent.Regions, sentAt)
	if err != nil {
		return err
	}
	return printLogTest(out, r, result)
}

func awaitLogTest(ctx context.Context, client *api.Client, r api.LogReceiver, asked []string, sentAt time.Time) (*api.LogReceiverTestResult, error) {
	limited, cancel := context.WithTimeout(ctx, logTestWait)
	defer cancel()
	deadline := time.Now().Add(logTestWait)
	unread := func(err error, when string) error {
		return exit.Wrap(exitCodeOf(err), fmt.Errorf("the test event was sent, but its result could not be read: %w; see it %s with: lyngbak log-receivers get %s", err, when, r.Name))
	}
	var result *api.LogReceiverTestResult
	var failed error
	var hold time.Duration
	for _, delay := range logTestDelays {
		if waitLogTest(limited, max(delay, hold)) != nil {
			break
		}
		hold = 0
		full, err := client.GetLogReceiver(limited, r.UUID)
		if limited.Err() != nil {
			break
		}
		failed = err
		status := api.StatusCode(err)
		switch {
		case status == http.StatusTooManyRequests:
			var refused *api.APIError
			if errors.As(err, &refused) {
				hold = refused.RetryAfter
			}
			if hold > time.Until(deadline) {
				return nil, unread(err, "in "+hold.String())
			}
			continue
		case status >= 400 && status < 500, api.StatusCode(err) == 0 && err != nil && !isTransportError(err):
			return nil, unread(err, "later")
		case err != nil || full.Test.Value == nil:
			continue
		}
		at, err := time.Parse(time.RFC3339, full.Test.Value.SentAt)
		if err != nil {
			continue
		}
		at, sentAt = at.Truncate(time.Second), sentAt.Truncate(time.Second)
		if at.After(sentAt) {
			return nil, exit.New(exit.CodeNetwork, fmt.Sprintf("another test of log receiver %s was sent meanwhile, so the result of this one is not known; see the other with: lyngbak log-receivers get %s", r.Name, r.Name))
		}
		if at.Before(sentAt) {
			continue
		}
		result = full.Test.Value
		for _, code := range asked {
			if !slices.ContainsFunc(result.Regions, func(region api.LogReceiverTestRegion) bool { return region.Region == code }) {
				result.Regions = append(result.Regions, api.LogReceiverTestRegion{Region: code, State: "pending"})
			}
		}
		if result.Outdated || !logTestUnanswered(result) {
			return result, nil
		}
	}
	if ctx.Err() != nil {
		return nil, exit.New(exit.CodeCancelled, "stopped waiting; the test event was sent, see: lyngbak log-receivers get "+r.Name)
	}
	if result == nil && failed != nil {
		return nil, unread(failed, "later")
	}
	return result, nil
}

func logTestPending(r api.LogReceiverTestRegion) bool {
	return r.State == "pending" || r.State == "failed" && r.Error != nil && r.Error.Class == "no_answer"
}

func logTestNotTried(r api.LogReceiverTestRegion) bool {
	return r.State == "not_tried" || r.State == "failed" && r.Error != nil && r.Error.Class == "too_soon"
}

func logTestUnanswered(t *api.LogReceiverTestResult) bool {
	return t == nil || t.State == "pending" || len(t.Regions) == 0 || slices.ContainsFunc(t.Regions, logTestPending)
}

func waitLogTest(ctx context.Context, delay time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(delay):
		return ctx.Err()
	}
}

func printLogTest(out io.Writer, r api.LogReceiver, result *api.LogReceiverTestResult) error {
	var failed, pending, untried, other []string
	if result != nil {
		for _, region := range result.Regions {
			name := logPlainText(region.Region)
			switch {
			case logTestPending(region):
				fmt.Fprintf(out, "%s: no answer yet\n", name)
				pending = append(pending, name)
				continue
			case logTestNotTried(region):
				untried = append(untried, name)
			case region.State == "failed":
				failed = append(failed, name)
			case region.State != "delivered":
				other = append(other, name)
			}
			fmt.Fprintln(out, logTestRegion(region))
		}
	}
	in := func(regions []string) string {
		if len(regions) == 0 {
			return ""
		}
		return " in " + strings.Join(regions, ", ")
	}
	switch {
	case result != nil && result.Outdated:
		return exit.New(exit.CodeNetwork, fmt.Sprintf("the test used earlier settings of log receiver %s, so it proves nothing about the current ones; test again: lyngbak log-receivers test %s", r.Name, r.Name))
	case len(failed) > 0:
		return exit.New(exit.CodeGeneral, fmt.Sprintf("the test event for log receiver %s did not arrive%s", r.Name, in(failed)))
	case logTestUnanswered(result):
		return exit.New(exit.CodeNetwork, fmt.Sprintf("no answer came%s within %s; the test event may still arrive, see: lyngbak log-receivers get %s", in(pending), logTestWait, r.Name))
	case len(untried) > 0:
		return exit.New(exit.CodeNetwork, fmt.Sprintf("the test event for log receiver %s was not tried%s, because another test had just run; that says nothing about the receiver; test again: lyngbak log-receivers test %s", r.Name, in(untried), r.Name))
	case len(other) > 0 || result.State != "delivered":
		return exit.New(exit.CodeGeneral, fmt.Sprintf("the test event for log receiver %s is not reported as delivered%s", r.Name, in(other)))
	}
	fmt.Fprintf(out, "The test event for %s arrived.\n", r.Name)
	return nil
}
