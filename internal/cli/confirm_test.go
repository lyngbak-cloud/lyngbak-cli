// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestConfirm(t *testing.T) {
	cases := []struct {
		in         string
		defaultYes bool
		want       bool
	}{
		{"y\n", false, true},
		{"yes\n", false, true},
		{"Y\n", false, true},
		{"n\n", true, false},
		{"no\n", true, false},
		{"\n", true, true},         // empty → default (yes)
		{"\n", false, false},       // empty → default (no)
		{"", true, true},           // EOF → default
		{"garbage\n", true, false}, // unrecognized → false
	}
	for _, c := range cases {
		var errBuf bytes.Buffer
		got, err := confirm("Generate a key?", c.defaultYes, strings.NewReader(c.in), &errBuf)
		if err != nil {
			t.Fatalf("confirm(%q): %v", c.in, err)
		}
		if got != c.want {
			t.Errorf("confirm(in=%q, defaultYes=%v) = %v; want %v", c.in, c.defaultYes, got, c.want)
		}
		if !strings.Contains(errBuf.String(), "Generate a key?") {
			t.Errorf("prompt not written to errOut: %q", errBuf.String())
		}
	}
}
