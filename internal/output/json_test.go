// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package output

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestJSON(t *testing.T) {
	type item struct {
		Name string `json:"name"`
		URL  string `json:"url"`
	}
	var nilItems []item
	tests := []struct {
		name string
		in   any
		want string
	}{
		{"object", item{Name: "a", URL: "https://x/?a=1&b=<2>"}, "{\n  \"name\": \"a\",\n  \"url\": \"https://x/?a=1&b=<2>\"\n}\n"},
		{"list", []item{{Name: "a"}}, "[\n  {\n    \"name\": \"a\",\n    \"url\": \"\"\n  }\n]\n"},
		{"nil list", nilItems, "[]\n"},
		{"empty list", []item{}, "[]\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := JSON(&buf, tt.in); err != nil {
				t.Fatalf("JSON: %v", err)
			}
			if buf.String() != tt.want {
				t.Errorf("got %q, want %q", buf.String(), tt.want)
			}
			if !json.Valid(buf.Bytes()) {
				t.Errorf("invalid JSON: %s", buf.String())
			}
		})
	}
}
