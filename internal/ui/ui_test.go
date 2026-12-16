// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package ui

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
)

func forcedPipe(t *testing.T) (*os.File, func() string) {
	t.Helper()
	t.Setenv("NO_COLOR", "")
	t.Setenv("CLICOLOR_FORCE", "1")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	return w, func() string {
		w.Close()
		b, _ := io.ReadAll(r)
		r.Close()
		return string(b)
	}
}

func TestEnabled(t *testing.T) {
	t.Setenv("CLICOLOR_FORCE", "1")
	if Enabled(&bytes.Buffer{}) {
		t.Error("a buffer is never coloured")
	}
	w, done := forcedPipe(t)
	defer done()
	if !Enabled(w) {
		t.Error("CLICOLOR_FORCE colours a pipe")
	}
	t.Setenv("NO_COLOR", "1")
	if Enabled(w) {
		t.Error("NO_COLOR wins over CLICOLOR_FORCE")
	}
}

func TestPlainWhenDisabled(t *testing.T) {
	var buf bytes.Buffer
	for _, got := range []string{Accent(&buf, "x"), Red(&buf, "x"), Status(&buf, "x"), Question(&buf, "x")} {
		if got != "x" {
			t.Errorf("got %q, want plain x", got)
		}
	}
	if Check(&buf) != "" {
		t.Error("no check mark without colour")
	}
}

func TestStatusDot(t *testing.T) {
	w, done := forcedPipe(t)
	defer done()
	t.Setenv("COLORTERM", "truecolor")
	t.Setenv("COLORFGBG", "")
	tests := []struct {
		state, color string
	}{
		{"running", "38;2;34;197;94"},
		{"deploying", "38;2;165;139;208"},
		{"failed", "38;2;248;113;113"},
		{"stopped", "\x1b[2m"},
	}
	for _, tt := range tests {
		got := Status(w, tt.state)
		if !strings.Contains(got, tt.color) || !strings.HasSuffix(got, " "+tt.state) {
			t.Errorf("Status(%q) = %q, want dot coloured %q", tt.state, got, tt.color)
		}
	}
	if got := Status(w, "-"); got != "-" {
		t.Errorf("Status(-) = %q", got)
	}
}

func TestLightBackground(t *testing.T) {
	w, done := forcedPipe(t)
	defer done()
	t.Setenv("COLORTERM", "")
	t.Setenv("COLORFGBG", "0;15")
	if got := Accent(w, "x"); !strings.Contains(got, "38;5;97") {
		t.Errorf("light background accent = %q", got)
	}
	t.Setenv("COLORFGBG", "15;0")
	if got := Accent(w, "x"); !strings.Contains(got, "38;5;140") {
		t.Errorf("dark background accent = %q", got)
	}
}

func TestSpinnerWithoutColour(t *testing.T) {
	var buf bytes.Buffer
	s := StartSpinner(&buf, "Waiting...", "Ctrl-C to cancel")
	s.Println("  state: starting")
	s.Done()
	if got, want := buf.String(), "Waiting... (Ctrl-C to cancel)\n  state: starting\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestSpinnerWithColour(t *testing.T) {
	w, done := forcedPipe(t)
	s := StartSpinner(w, "Creating app...", "")
	s.Println("note")
	s.Done()
	out := done()
	if !strings.Contains(out, "note\n") || !strings.HasSuffix(out, "Creating app... \x1b["+green.sgr()+"mdone\x1b[0m\n") {
		t.Errorf("output = %q", out)
	}
}

func TestMarkShape(t *testing.T) {
	lines := renderMark(parsePath(markTail), parsePath(markBack), parsePath(markWater))
	if len(lines) != markRows {
		t.Fatalf("rows = %d, want %d", len(lines), markRows)
	}
	for i, l := range lines {
		if n := len([]rune(l)); n > markCols {
			t.Errorf("row %d is %d cells wide, max %d", i, n, markCols)
		}
		if strings.TrimSpace(l) == "" {
			t.Errorf("row %d is empty", i)
		}
	}
}

func TestMarkSilentWithoutColour(t *testing.T) {
	var buf bytes.Buffer
	Mark(&buf)
	if buf.Len() != 0 {
		t.Errorf("Mark wrote %q to a non-terminal", buf.String())
	}
}
