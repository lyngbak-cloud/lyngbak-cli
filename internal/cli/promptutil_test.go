// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/target"
)

var pickerChoices = []target.Choice{
	{ID: "p1", Label: "alpha"},
	{ID: "p2", Label: "beta"},
	{ID: "p3", Label: "gamma"},
}

func TestSelectFromListValidSelection(t *testing.T) {
	var errBuf bytes.Buffer
	got, err := selectFromList("Select a project:", pickerChoices, strings.NewReader("2\n"), &errBuf)
	if err != nil {
		t.Fatalf("selectFromList: %v", err)
	}
	if got != "p2" {
		t.Errorf("got %q, want p2", got)
	}
	out := errBuf.String()
	if !strings.Contains(out, "Select a project:") {
		t.Errorf("prompt text missing from stderr: %q", out)
	}
	// The numbered menu and the choose-line render to errOut (stdout stays pipeable).
	for _, want := range []string{"1) alpha", "2) beta", "3) gamma", "Choose [1-3]"} {
		if !strings.Contains(out, want) {
			t.Errorf("menu missing %q:\n%s", want, out)
		}
	}
}

func TestSelectFromListOutOfRangeRejected(t *testing.T) {
	_, err := selectFromList("Select:", pickerChoices, strings.NewReader("99\n"), &bytes.Buffer{})
	if err == nil {
		t.Fatalf("expected out-of-range error")
	}
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeUsage {
		t.Errorf("expected CodeUsage, got %v", err)
	}
}

func TestSelectFromListNonNumericRejected(t *testing.T) {
	_, err := selectFromList("Select:", pickerChoices, strings.NewReader("two\n"), &bytes.Buffer{})
	if err == nil {
		t.Fatalf("expected non-numeric rejection")
	}
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeUsage {
		t.Errorf("expected CodeUsage, got %v", err)
	}
}

func TestSelectFromListEmptyPicksDefault(t *testing.T) {
	// Enter on an empty line selects item 1 (the default).
	got, err := selectFromList("Select:", pickerChoices, strings.NewReader("\n"), &bytes.Buffer{})
	if err != nil {
		t.Fatalf("selectFromList: %v", err)
	}
	if got != "p1" {
		t.Errorf("empty input = %q, want p1 (default item 1)", got)
	}
}

func TestSelectFromListEOFPicksDefault(t *testing.T) {
	// Immediate EOF (no input) is treated as empty → default item 1.
	got, err := selectFromList("Select:", pickerChoices, strings.NewReader(""), &bytes.Buffer{})
	if err != nil {
		t.Fatalf("selectFromList: %v", err)
	}
	if got != "p1" {
		t.Errorf("EOF = %q, want p1 (default item 1)", got)
	}
}
