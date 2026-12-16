// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package exit

import (
	"errors"
	"testing"
)

func TestWrapNilReturnsNil(t *testing.T) {
	if got := Wrap(CodeGeneral, nil); got != nil {
		t.Fatalf("Wrap(_, nil) = %v, want nil", got)
	}
}

// A typed-nil *Error returned through the error interface would silently
// trip every `if err != nil` check.
func TestWrapNilIsTrueNilInErrorContext(t *testing.T) {
	var err error = Wrap(CodeGeneral, nil)
	if err != nil {
		t.Fatalf("Wrap(_, nil) stored as error must be true nil, got non-nil: %v", err)
	}
}

func TestErrorMessageDoesNotIncludeCode(t *testing.T) {
	e := New(CodeAuthRequired, "not logged in")
	if e.Error() != "not logged in" {
		t.Fatalf("Error() = %q, want %q (code must NOT appear in the message)", e.Error(), "not logged in")
	}
}

func TestErrorsIsTraversesWrapper(t *testing.T) {
	sentinel := errors.New("sentinel")
	if !errors.Is(Wrap(CodeNetwork, sentinel), sentinel) {
		t.Fatalf("errors.Is should traverse *Error to the wrapped sentinel")
	}
}

func TestErrorsAsExtractsCode(t *testing.T) {
	wrapped := Wrap(CodeAuthRequired, errors.New("rejected"))
	var as *Error
	if !errors.As(wrapped, &as) {
		t.Fatalf("errors.As should match *Error")
	}
	if as.Code != CodeAuthRequired {
		t.Fatalf("Code = %d, want %d", as.Code, CodeAuthRequired)
	}
}

func TestCodesContractStable(t *testing.T) {
	cases := []struct {
		name string
		got  int
		want int
	}{
		{"CodeOK", CodeOK, 0},
		{"CodeGeneral", CodeGeneral, 1},
		{"CodeUsage", CodeUsage, 2},
		{"CodeAuthRequired", CodeAuthRequired, 3},
		{"CodeNotFound", CodeNotFound, 4},
		{"CodePermissionDenied", CodePermissionDenied, 5},
		{"CodeNetwork", CodeNetwork, 6},
		{"CodeCancelled", CodeCancelled, 7},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s = %d, want %d", tc.name, tc.got, tc.want)
		}
	}
}
