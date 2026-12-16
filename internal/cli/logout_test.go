// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

type logoutResult struct {
	stdout, stderr string
	err            error
	exitCode       int
}

func runLogoutCmd(t *testing.T) logoutResult {
	t.Helper()
	cmd := newLogoutCmd()
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs([]string{})

	err := cmd.ExecuteContext(context.Background())
	r := logoutResult{stdout: outBuf.String(), stderr: errBuf.String(), err: err}
	var ee *exit.Error
	if errors.As(err, &ee) {
		r.exitCode = ee.Code
	}
	return r
}

func TestLogoutWithCredentialFile(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_ANY")
	path, _ := credentials.Path()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("seed: expected creds file: %v", err)
	}

	r := runLogoutCmd(t)
	if r.err != nil {
		t.Fatalf("logout: %v", r.err)
	}
	if r.exitCode != 0 {
		t.Errorf("exit code = %d, want 0", r.exitCode)
	}
	if !strings.Contains(r.stdout, "Logged out.") {
		t.Errorf("stdout missing 'Logged out.': %q", r.stdout)
	}
	if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("creds file should be gone, stat err = %v", statErr)
	}
}

func TestLogoutIsIdempotentWhenAbsent(t *testing.T) {
	withTempHome(t)
	// no stashCreds; file absent from the start
	r := runLogoutCmd(t)
	if r.err != nil {
		t.Fatalf("logout on absent file: %v", r.err)
	}
	if !strings.Contains(r.stdout, "Logged out.") {
		t.Errorf("stdout missing 'Logged out.': %q", r.stdout)
	}
}

func TestLogoutTwiceIsIdempotent(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_ANY")
	if r := runLogoutCmd(t); r.err != nil {
		t.Fatalf("first logout: %v", r.err)
	}
	if r := runLogoutCmd(t); r.err != nil {
		t.Fatalf("second logout (idempotent): %v", r.err)
	}
}
