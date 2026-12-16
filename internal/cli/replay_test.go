// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/target"
)

func TestRetryAfterCheckoutReplaysAnswers(t *testing.T) {
	refused := checkoutErr(t)
	sizes := []target.Choice{{ID: "free", Label: "free"}, {ID: "small", Label: "small"}, {ID: "big", Label: "big"}}
	afterPayment := sizes[1:]

	t.Run("the retry reuses the size and the confirmation", func(t *testing.T) {
		stubCheckout(t, true, true, nil)
		inputs := []string{"2\n", "y\n"}
		calls := 0
		var picked []string
		var confirmed []bool
		var errOut bytes.Buffer
		run := func() error {
			calls++
			choices := sizes
			if calls > 1 {
				choices = afterPayment
			}
			in := strings.NewReader("")
			if calls == 1 {
				in = strings.NewReader(inputs[0])
			}
			id, err := selectFromList("Select a size:", choices, in, &errOut)
			if err != nil {
				return err
			}
			picked = append(picked, id)
			if calls == 1 {
				in = strings.NewReader(inputs[1])
			}
			ok, err := confirm("Create this app?", false, in, &errOut)
			if err != nil {
				return err
			}
			confirmed = append(confirmed, ok)
			if calls == 1 {
				return refused
			}
			return nil
		}
		if err := RetryAfterCheckout(run, strings.NewReader("\n\n"), &errOut); err != nil {
			t.Fatalf("err = %v", err)
		}
		if calls != 2 || strings.Join(picked, ",") != "small,small" || len(confirmed) != 2 || !confirmed[1] {
			t.Fatalf("calls = %d, picked = %v, confirmed = %v", calls, picked, confirmed)
		}
		out := errOut.String()
		if !strings.Contains(out, "Continuing with your earlier answers.") || !strings.Contains(out, "Select a size: small") || !strings.Contains(out, "y (answered before the checkout)") {
			t.Errorf("replay not shown: %q", out)
		}
	})

	t.Run("an answer no longer offered is asked again", func(t *testing.T) {
		stubCheckout(t, true, true, nil)
		calls := 0
		var picked []string
		run := func() error {
			calls++
			in, choices := strings.NewReader("1\n"), sizes
			if calls > 1 {
				in, choices = strings.NewReader("2\n"), afterPayment
			}
			id, err := selectFromList("Select a size:", choices, in, &bytes.Buffer{})
			if err != nil {
				return err
			}
			picked = append(picked, id)
			if calls == 1 {
				return refused
			}
			return nil
		}
		if err := RetryAfterCheckout(run, strings.NewReader("\n\n"), &bytes.Buffer{}); err != nil {
			t.Fatalf("err = %v", err)
		}
		if strings.Join(picked, ",") != "free,big" {
			t.Errorf("picked = %v, want free then a fresh answer", picked)
		}
	})

	t.Run("a declined confirmation is not replayed", func(t *testing.T) {
		answers.reset()
		answers.record("Delete it?", "n")
		answers.replayRecorded()
		ok, _ := confirm("Delete it?", false, strings.NewReader("y\n"), &bytes.Buffer{})
		if !ok {
			t.Errorf("the replayed no was used instead of asking")
		}
		answers.reset()
	})

	t.Run("answers do not leak out of the retry", func(t *testing.T) {
		stubCheckout(t, true, true, nil)
		_ = RetryAfterCheckout(func() error {
			_, err := selectFromList("Select a size:", sizes, strings.NewReader("3\n"), &bytes.Buffer{})
			return err
		}, strings.NewReader(""), &bytes.Buffer{})
		id, _ := selectFromList("Select a size:", sizes, strings.NewReader("1\n"), &bytes.Buffer{})
		if id != "free" {
			t.Errorf("id = %q, want a fresh answer", id)
		}
	})
}
