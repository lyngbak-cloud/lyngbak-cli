// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

// Package exit holds the CLI's exit-code contract and a typed error
// wrapper that propagates the right code from any command path up to
// main, which translates it into the process exit code.
//
// The codes are listed in the README so scripts and
// CI integrations can rely on stable codes across releases.
package exit

import "fmt"

// Exit codes are the contract listed in the README.
const (
	CodeOK               = 0
	CodeGeneral          = 1
	CodeUsage            = 2
	CodeAuthRequired     = 3
	CodeNotFound         = 4
	CodePermissionDenied = 5
	CodeNetwork          = 6
	CodeCancelled        = 7
)

// Error wraps an underlying error with the exit code main should use.
// Error() returns the underlying message unchanged; the code is
// communicated via process exit, never via stderr text.
type Error struct {
	Code int
	Err  error
}

func (e *Error) Error() string {
	if e == nil || e.Err == nil {
		return ""
	}
	return e.Err.Error()
}

func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// Wrap returns err wrapped in an *Error with the given code. It returns a
// true nil (not a typed-nil *Error) when err is nil, so callers can safely
// write `return exit.Wrap(...)` from any function returning `error`.
func Wrap(code int, err error) error {
	if err == nil {
		return nil
	}
	return &Error{Code: code, Err: err}
}

// New returns an *Error with the given code and a fresh error from msg.
func New(code int, msg string) *Error {
	return &Error{Code: code, Err: fmt.Errorf("%s", msg)}
}
