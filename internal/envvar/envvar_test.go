// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package envvar

import "testing"

func TestLookup(t *testing.T) {
	cases := []struct {
		name, value, want string
	}{
		{"unset", "", ""},
		{"trimmed", " web ", "web"},
		{"blank", "  ", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("LYNGBAK_APP", tc.value)
			t.Setenv("MIGET_APP", "old")
			v, from := Lookup("LYNGBAK_APP")
			if v != tc.want || from != "LYNGBAK_APP" {
				t.Fatalf("Lookup = %q, %q; want %q, LYNGBAK_APP", v, from, tc.want)
			}
		})
	}
}
