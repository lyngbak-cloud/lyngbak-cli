// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestSecretNeverFormatted(t *testing.T) {
	const raw = "c2VjcmV0"
	s := Secret(raw)
	holder := struct {
		Name string
		S    Secret
		P    *Secret
	}{"n", s, &s}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%10s"} {
		for _, arg := range []any{s, &s, holder, &holder} {
			if out := fmt.Sprintf(verb, arg); strings.Contains(out, raw) || strings.Contains(strings.ToLower(out), fmt.Sprintf("%x", raw)) {
				t.Errorf("%s of %T leaks the secret: %s", verb, arg, out)
			}
		}
	}
	if Secret("").String() != "" || s.Reveal() != raw {
		t.Error("Secret String/Reveal")
	}
	data, err := json.Marshal(holder)
	if err != nil || !strings.Contains(string(data), `"S":"`+raw+`"`) {
		t.Errorf("JSON = %s, %v", data, err)
	}
}
