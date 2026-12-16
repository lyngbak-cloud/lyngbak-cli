// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const testCheckoutURL = "https://app.lyngbak.com/checkout/xyz"

func checkoutErr(t *testing.T) error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"error":"Usage Billing requires a subscription","checkout_url":"` + testCheckoutURL + `"}`))
	}))
	defer srv.Close()
	_, err := api.NewClient("lyngbak_live_OK", api.WithBaseURL(srv.URL)).ListSSHKeys(t.Context())
	if api.CheckoutURL(err) != testCheckoutURL {
		t.Fatalf("CheckoutURL(%v) = %q", err, api.CheckoutURL(err))
	}
	return err
}

type checkoutStubs struct {
	opened []string
}

func stubCheckout(t *testing.T, tty, browser bool, openErr error) *checkoutStubs {
	t.Helper()
	s := &checkoutStubs{}
	oldInteractive, oldAvailable, oldOpen := checkoutInteractive, browserAvailable, openBrowser
	checkoutInteractive = func(io.Reader, io.Writer) bool { return tty }
	browserAvailable = func() bool { return browser }
	openBrowser = func(link string) error {
		s.opened = append(s.opened, link)
		return openErr
	}
	t.Cleanup(func() { checkoutInteractive, browserAvailable, openBrowser = oldInteractive, oldAvailable, oldOpen })
	return s
}

func failsOnce(refused error, calls *int) func() error {
	return func() error {
		*calls++
		if *calls == 1 {
			return refused
		}
		return nil
	}
}

func TestRetryAfterCheckout(t *testing.T) {
	refused := checkoutErr(t)

	t.Run("opens the checkout and runs the command again", func(t *testing.T) {
		s := stubCheckout(t, true, true, nil)
		calls := 0
		var errOut bytes.Buffer
		err := RetryAfterCheckout(failsOnce(refused, &calls), strings.NewReader("\n\n"), &errOut)
		if err != nil || calls != 2 {
			t.Fatalf("err = %v, calls = %d; want nil after 2", err, calls)
		}
		if len(s.opened) != 1 || s.opened[0] != testCheckoutURL {
			t.Errorf("opened %v, want the checkout link", s.opened)
		}
		if !strings.Contains(errOut.String(), "Usage Billing requires a subscription") {
			t.Errorf("refusal not shown: %q", errOut.String())
		}
	})

	t.Run("declining keeps the refusal and its exit code", func(t *testing.T) {
		s := stubCheckout(t, true, true, nil)
		calls := 0
		err := RetryAfterCheckout(func() error { calls++; return refused }, strings.NewReader("n\n"), io.Discard)
		if calls != 1 || len(s.opened) != 0 {
			t.Errorf("calls = %d, opened = %v; want 1 call, nothing opened", calls, s.opened)
		}
		var ee *exit.Error
		if !AlreadyShown(err) || !errors.As(err, &ee) || ee.Code != exit.CodeNetwork {
			t.Errorf("err = %v, want the shown refusal with exit %d", err, exit.CodeNetwork)
		}
	})

	t.Run("no browser prints the link and still waits", func(t *testing.T) {
		s := stubCheckout(t, true, false, nil)
		calls := 0
		var errOut bytes.Buffer
		err := RetryAfterCheckout(failsOnce(refused, &calls), strings.NewReader("\n"), &errOut)
		if err != nil || calls != 2 || len(s.opened) != 0 {
			t.Errorf("err = %v, calls = %d, opened = %v", err, calls, s.opened)
		}
		if !strings.Contains(errOut.String(), "Open this link in a browser to pay: "+testCheckoutURL) {
			t.Errorf("link not printed: %q", errOut.String())
		}
	})

	t.Run("a failed open prints the link", func(t *testing.T) {
		stubCheckout(t, true, true, errors.New("no opener"))
		calls := 0
		var errOut bytes.Buffer
		_ = RetryAfterCheckout(failsOnce(refused, &calls), strings.NewReader("\n\n"), &errOut)
		if !strings.Contains(errOut.String(), "open this link to pay: "+testCheckoutURL) {
			t.Errorf("link not printed: %q", errOut.String())
		}
	})

	t.Run("end of input at the browser prompt opens nothing", func(t *testing.T) {
		s := stubCheckout(t, true, true, nil)
		calls := 0
		err := RetryAfterCheckout(func() error { calls++; return refused }, strings.NewReader(""), io.Discard)
		if calls != 1 || len(s.opened) != 0 || !AlreadyShown(err) {
			t.Errorf("calls = %d, opened = %v, err = %v", calls, s.opened, err)
		}
	})

	t.Run("end of input stops without a retry", func(t *testing.T) {
		stubCheckout(t, true, true, nil)
		calls := 0
		err := RetryAfterCheckout(func() error { calls++; return refused }, strings.NewReader("\n"), io.Discard)
		if calls != 1 || !AlreadyShown(err) {
			t.Errorf("calls = %d, err = %v", calls, err)
		}
	})

	t.Run("without a terminal nothing changes", func(t *testing.T) {
		s := stubCheckout(t, false, true, nil)
		calls := 0
		err := RetryAfterCheckout(func() error { calls++; return refused }, strings.NewReader("\n"), io.Discard)
		if calls != 1 || err != refused || AlreadyShown(err) || len(s.opened) != 0 {
			t.Errorf("calls = %d, err = %v, opened = %v", calls, err, s.opened)
		}
		if !strings.Contains(err.Error(), "complete checkout at "+testCheckoutURL) {
			t.Errorf("err = %v, want the checkout link in the message", err)
		}
	})

	t.Run("other errors pass through", func(t *testing.T) {
		stubCheckout(t, true, true, nil)
		other := exit.New(exit.CodeNotFound, "app not found")
		calls := 0
		err := RetryAfterCheckout(func() error { calls++; return other }, strings.NewReader("\n"), io.Discard)
		if calls != 1 || err != other {
			t.Errorf("calls = %d, err = %v", calls, err)
		}
	})
}

func TestMaybeOpenCheckout(t *testing.T) {
	for _, tc := range []struct {
		name          string
		tty, browser  bool
		input         string
		wantOpened    int
		wantPromptOut bool
	}{
		{"terminal with a browser, default yes", true, true, "\n", 1, true},
		{"terminal with a browser, declined", true, true, "n\n", 0, true},
		{"terminal with a browser, end of input", true, true, "", 0, true},
		{"no browser", true, false, "\n", 0, false},
		{"no terminal", false, true, "\n", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := stubCheckout(t, tc.tty, tc.browser, nil)
			var errOut bytes.Buffer
			maybeOpenCheckout(testCheckoutURL, strings.NewReader(tc.input), &errOut)
			if len(s.opened) != tc.wantOpened {
				t.Errorf("opened %v, want %d", s.opened, tc.wantOpened)
			}
			if got := strings.Contains(errOut.String(), "Open the checkout in your browser?"); got != tc.wantPromptOut {
				t.Errorf("prompt shown = %v, want %v (%q)", got, tc.wantPromptOut, errOut.String())
			}
		})
	}
}
