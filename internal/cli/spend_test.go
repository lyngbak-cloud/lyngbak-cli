// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

func TestConfirmSpend(t *testing.T) {
	cases := []struct {
		name        string
		yes         bool
		interactive bool
		stdin       string
		wantCode    int // 0 = proceed
		wantPrompt  bool
	}{
		{"--yes proceeds without prompting", true, false, "", 0, false},
		{"--yes wins over a terminal", true, true, "n\n", 0, false},
		{"no terminal refuses", false, false, "y\n", exit.CodeUsage, false},
		{"y proceeds", false, true, "y\n", 0, true},
		{"yes proceeds", false, true, "YES\n", 0, true},
		{"n cancels", false, true, "n\n", exit.CodeCancelled, true},
		{"Enter cancels", false, true, "\n", exit.CodeCancelled, true},
		{"EOF cancels", false, true, "", exit.CodeCancelled, true},
		{"anything else cancels", false, true, "sure\n", exit.CodeCancelled, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var errOut bytes.Buffer
			err := confirmSpend("About to buy X for $5.00/month.", "Buy this compute?", tc.yes,
				func(io.Reader) bool { return tc.interactive }, strings.NewReader(tc.stdin), &errOut)
			if tc.wantCode == 0 {
				if err != nil {
					t.Fatalf("confirmSpend: %v", err)
				}
			} else {
				var ee *exit.Error
				if !errors.As(err, &ee) || ee.Code != tc.wantCode {
					t.Fatalf("err = %v, want exit code %d", err, tc.wantCode)
				}
			}
			if !strings.Contains(errOut.String(), "About to buy X for $5.00/month.") {
				t.Errorf("summary not printed: %q", errOut.String())
			}
			if got := strings.Contains(errOut.String(), "Buy this compute? [y/N]"); got != tc.wantPrompt {
				t.Errorf("prompt shown = %v, want %v: %q", got, tc.wantPrompt, errOut.String())
			}
		})
	}
}

func TestFormatCents(t *testing.T) {
	for cents, want := range map[int]string{0: "$0.00", 5: "$0.05", -5: "-$0.05", 500: "$5.00", 650: "$6.50", -650: "-$6.50", 163200: "$1632.00"} {
		if got := formatCents(cents); got != want {
			t.Errorf("formatCents(%d) = %q, want %q", cents, got, want)
		}
	}
	for cents, want := range map[int]string{0: "+$0.00", 650: "+$6.50", -650: "-$6.50", -5: "-$0.05"} {
		if got := signedCents(cents); got != want {
			t.Errorf("signedCents(%d) = %q, want %q", cents, got, want)
		}
	}
}
