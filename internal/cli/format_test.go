// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

func TestParseClock(t *testing.T) {
	for _, tc := range []struct {
		in     string
		h, m   int
		wantOK bool
	}{
		{"03:30", 3, 30, true},
		{"3:30", 3, 30, true},
		{"00:00", 0, 0, true},
		{"23:59", 23, 59, true},
		{"24:00", 0, 0, false},
		{"12:60", 0, 0, false},
		{"9:5", 0, 0, false},
		{"123:00", 0, 0, false},
		{"09", 0, 0, false},
		{"", 0, 0, false},
	} {
		h, m, ok := parseClock(tc.in)
		if ok != tc.wantOK || (ok && (h != tc.h || m != tc.m)) {
			t.Errorf("parseClock(%q) = %d, %d, %v; want %d, %d, %v", tc.in, h, m, ok, tc.h, tc.m, tc.wantOK)
		}
	}
}

func TestFormatBytes(t *testing.T) {
	for _, tc := range []struct {
		in   int64
		want string
	}{{0, "0"}, {-1, "0"}, {536870912, "512Mi"}, {1073741824, "1Gi"}, {1610612736, "1536Mi"}, {268435456 + 1, "256Mi"}} {
		if got := formatBytes(tc.in); got != tc.want {
			t.Errorf("formatBytes(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
	if got := formatGiB(0.1); got != "0.1Gi" {
		t.Errorf("formatGiB(0.1) = %q", got)
	}
}

func TestConfirmTypedName(t *testing.T) {
	cases := []struct {
		name        string
		typed       string
		yes         bool
		interactive bool
		stdin       string
		wantCode    int
		wantErr     string
	}{
		{"typed name confirms", "db", false, true, "db\n", 0, ""},
		{"typed name without newline confirms", "db", false, true, "db", 0, ""},
		{"--yes skips the prompt", "db", true, false, "", 0, ""},
		{"no terminal refuses", "db", false, false, "", exit.CodeUsage, "refusing without confirmation; pass --yes"},
		{"wrong name cancels", "db", false, true, "dbx\n", exit.CodeCancelled, "cancelled; nothing was changed"},
		{"bare enter cancels", "db", false, true, "\n", exit.CodeCancelled, "cancelled; nothing was changed"},
		{"empty name is refused even with --yes", "", true, true, "\n", exit.CodeGeneral, "lyngbak API returned an invalid response: add-on has no name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var errOut bytes.Buffer
			err := confirmTypedName(strings.NewReader(tc.stdin), &errOut, func(io.Reader) bool { return tc.interactive }, tc.yes, "add-on", tc.typed)
			if tc.wantCode == 0 {
				if err != nil {
					t.Fatalf("err = %v", err)
				}
			} else if exitCodeOf(err) != tc.wantCode || err.Error() != tc.wantErr {
				t.Fatalf("err = %v (exit %d), want %q (exit %d)", err, exitCodeOf(err), tc.wantErr, tc.wantCode)
			}
			prompted := strings.Contains(errOut.String(), "Type the add-on name to confirm (db): ")
			if prompted != (tc.interactive && !tc.yes && tc.typed != "") {
				t.Errorf("stderr = %q", errOut.String())
			}
		})
	}
}

func TestHumanBytes(t *testing.T) {
	cases := map[int64]string{0: "0B", 1023: "1023B", 1536: "1.5Ki", 1 << 20: "1.0Mi", 107374182: "102.4Mi", 5 << 30: "5.0Gi"}
	for in, want := range cases {
		if got := humanBytes(in); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", in, got, want)
		}
	}
}
