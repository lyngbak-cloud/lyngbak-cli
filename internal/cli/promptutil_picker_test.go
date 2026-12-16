// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"reflect"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/target"
)

func TestPickerOffset(t *testing.T) {
	tests := []struct{ sel, offset, visible, want int }{
		{0, 0, 5, 0},
		{4, 0, 5, 0},
		{5, 0, 5, 1},
		{9, 1, 5, 5},
		{2, 5, 5, 2},
	}
	for _, tt := range tests {
		if got := pickerOffset(tt.sel, tt.offset, tt.visible); got != tt.want {
			t.Errorf("pickerOffset(%d, %d, %d) = %d, want %d", tt.sel, tt.offset, tt.visible, got, tt.want)
		}
	}
}

func TestPickerRows(t *testing.T) {
	choices := []target.Choice{{ID: "a", Label: "alpha"}, {ID: "b", Label: "bravo-with-a-very-long-label"}, {ID: "c", Label: "charlie"}, {ID: "d", Label: "delta"}}
	tests := []struct {
		name                 string
		sel, offset, visible int
		width                int
		want                 []string
	}{
		{"all fit", 0, 0, 4, 80, []string{"> alpha", "  bravo-with-a-very-long-label", "  charlie", "  delta"}},
		{"windowed", 2, 1, 2, 80, []string{"  bravo-with-a-very-long-label", "> charlie", "  (3 of 4, ↑/↓ to scroll)"}},
		{"truncated", 1, 0, 4, 16, []string{"  alpha", "> bravo-with-a…", "  charlie", "  delta"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := pickerRows(choices, tt.sel, tt.offset, tt.visible, tt.width); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
