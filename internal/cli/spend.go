// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// isTransportError reports a failure where the request may have reached
// the server and been acted on (timeout, dropped connection). API
// rejections share CodeNetwork but are definitive, so they don't count.
func isTransportError(err error) bool {
	var ee *exit.Error
	return errors.As(err, &ee) && ee.Code == exit.CodeNetwork && api.StatusCode(err) == 0 && !strings.HasPrefix(ee.Error(), "lyngbak API rejected")
}

// exitCodeOf returns err's exit code, or CodeGeneral when it carries none.
func exitCodeOf(err error) int {
	var ee *exit.Error
	if errors.As(err, &ee) {
		return ee.Code
	}
	return exit.CodeGeneral
}

// confirmSpend gates every action that costs money. It prints summary to
// errOut, then: --yes proceeds; no terminal refuses (silence is never
// consent); otherwise it asks question with a default of No.
func confirmSpend(summary, question string, yes bool, interactive func(io.Reader) bool, in io.Reader, errOut io.Writer) error {
	fmt.Fprintln(errOut, summary)
	if yes {
		return nil
	}
	if !interactive(in) {
		return exit.New(exit.CodeUsage, "refusing to spend without confirmation; pass --yes")
	}
	ok, err := confirm(question, false, in, errOut)
	if err != nil {
		return err
	}
	if !ok {
		return exit.New(exit.CodeCancelled, "cancelled; nothing was bought")
	}
	return nil
}

// formatCents renders a price in cents as dollars, e.g. 650 → "$6.50".
func formatCents(cents int) string {
	if cents < 0 {
		return "-" + formatCents(-cents)
	}
	return fmt.Sprintf("$%d.%02d", cents/100, cents%100)
}
