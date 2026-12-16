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
	"strings"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/ui"
)

const (
	defaultLoginInterval = 5 * time.Second
	maxDeviceNameRunes   = 100
)

var (
	loginInteractive = isTTY
	loginNow         = time.Now
	loginSleep       = sleepContext
	hostname         = os.Hostname
)

type issuedToken struct {
	byLogin   bool
	expiresAt time.Time
}

func browserLogin(ctx context.Context, newClient clientFactory, openIt bool, errOut io.Writer) (string, issuedToken, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()

	client := newClient("")
	session, err := client.StartCLISession(ctx, deviceName())
	if err != nil {
		return "", issuedToken{}, loginCancelled(ctx, err)
	}
	fmt.Fprintf(errOut, "Your one-time code: %s\n", ui.AccentBold(errOut, session.UserCode))
	url := ui.Accent(errOut, session.VerificationURL)
	if openIt && browserAvailable() && openBrowser(session.VerificationURL) == nil {
		fmt.Fprintf(errOut, "Opening %s in your browser; check that it shows the same code, then approve.\n", url)
	} else {
		fmt.Fprintf(errOut, "Open this URL on any device and check that it shows the same code: %s\n", url)
	}
	spin := ui.StartSpinner(errOut, "Waiting for approval...", "Ctrl-C to cancel")

	granted, err := pollLogin(ctx, client, session)
	if err != nil {
		spin.Fail()
		return "", issuedToken{}, err
	}
	spin.Done()
	return granted.Token, issuedToken{byLogin: true, expiresAt: granted.ExpiresAt}, nil
}

func pollLogin(ctx context.Context, client *api.Client, session *api.CLISession) (*api.CLISessionToken, error) {
	interval := time.Duration(session.Interval) * time.Second
	if interval <= 0 {
		interval = defaultLoginInterval
	}
	wait := interval
	for {
		if err := loginSleep(ctx, wait); err != nil {
			return nil, loginCancelled(ctx, err)
		}
		if !session.ExpiresAt.IsZero() && loginNow().After(session.ExpiresAt) {
			return nil, loginEnded("expired")
		}
		granted, err := client.PollCLISession(ctx, session.ID, session.PollSecret)
		if err == nil {
			if granted.Status == "approved" && granted.Token != "" {
				return granted, nil
			}
			wait = interval
			continue
		}
		if ctx.Err() != nil {
			return nil, loginCancelled(ctx, err)
		}
		var ae *api.APIError
		if !errors.As(err, &ae) {
			return nil, err
		}
		switch ae.StatusCode {
		case 429:
			wait = max(ae.RetryAfter, interval)
		case 410:
			return nil, loginEnded(ae.Status)
		case 404:
			return nil, exit.New(exit.CodeAuthRequired, "login session not found; run lyngbak login again")
		default:
			return nil, err
		}
	}
}

func loginEnded(status string) error {
	switch status {
	case "denied":
		return exit.New(exit.CodeAuthRequired, "the login was denied in the browser")
	case "expired":
		return exit.New(exit.CodeAuthRequired, "the login code expired before it was approved; run lyngbak login again")
	case "redeemed":
		return exit.New(exit.CodeAuthRequired, "this login was already used; run lyngbak login again")
	default:
		return exit.New(exit.CodeAuthRequired, "the login ended without a token; run lyngbak login again")
	}
}

func loginCancelled(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return exit.New(exit.CodeCancelled, "login cancelled")
	}
	return err
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func deviceName() string {
	name, err := hostname()
	name = strings.TrimSpace(name)
	if err != nil || name == "" {
		return "unknown"
	}
	if r := []rune(name); len(r) > maxDeviceNameRunes {
		name = string(r[:maxDeviceNameRunes])
	}
	return name
}
