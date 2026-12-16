// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/browser"
)

var (
	browserAvailable    = browser.Available
	openBrowser         = browser.Open
	checkoutInteractive = func(in io.Reader, errOut io.Writer) bool { return isTTY(in) && isTerminalWriter(errOut) }
)

func RetryAfterCheckout(run func() error, in io.Reader, errOut io.Writer) error {
	lines := bufio.NewReader(in)
	answers.reset()
	defer answers.reset()
	for {
		err := run()
		link := api.CheckoutURL(err)
		if link == "" || !checkoutInteractive(in, errOut) {
			return err
		}
		fmt.Fprintln(errOut, errorLine(err))
		if !offerCheckout(link, lines, errOut) {
			return errAlreadyShown{err}
		}
		fmt.Fprint(errOut, "Press Enter once the payment is complete to run the command again (Ctrl-C to stop) ")
		if _, readErr := lines.ReadString('\n'); readErr != nil {
			fmt.Fprintln(errOut)
			return errAlreadyShown{err}
		}
		fmt.Fprintln(errOut, "Continuing with your earlier answers.")
		answers.replayRecorded()
	}
}

func offerCheckout(link string, in *bufio.Reader, errOut io.Writer) bool {
	if !browserAvailable() {
		fmt.Fprintf(errOut, "Open this link in a browser to pay: %s\n", link)
		return true
	}
	if !askToOpen(in, errOut) {
		return false
	}
	if err := openBrowser(link); err != nil {
		fmt.Fprintf(errOut, "Could not open a browser; open this link to pay: %s\n", link)
	}
	return true
}

func maybeOpenCheckout(link string, in io.Reader, errOut io.Writer) {
	if !checkoutInteractive(in, errOut) || !browserAvailable() {
		return
	}
	if askToOpen(bufio.NewReader(in), errOut) {
		if err := openBrowser(link); err != nil {
			fmt.Fprintln(errOut, "Could not open a browser; use the link above.")
		}
	}
}

func askToOpen(in *bufio.Reader, errOut io.Writer) bool {
	fmt.Fprint(errOut, "Open the checkout in your browser? [Y/n] ")
	line, err := in.ReadString('\n')
	if err != nil {
		fmt.Fprintln(errOut)
		return false
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "", "y", "yes":
		return true
	default:
		return false
	}
}

func errorLine(err error) string {
	msg := err.Error()
	if strings.HasPrefix(msg, "lyngbak") {
		return msg
	}
	return "lyngbak: " + msg
}

type errAlreadyShown struct{ error }

func (e errAlreadyShown) Unwrap() error { return e.error }

func AlreadyShown(err error) bool {
	var shown errAlreadyShown
	return errors.As(err, &shown)
}
