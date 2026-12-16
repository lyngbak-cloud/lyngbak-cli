// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package browser

import (
	"reflect"
	"testing"
)

func stub(t *testing.T, os string, env map[string]string) *[]string {
	t.Helper()
	var got []string
	oldStart, oldEnv, oldOS := start, getenv, goos
	start = func(name string, args ...string) error {
		got = append([]string{name}, args...)
		return nil
	}
	getenv = func(k string) string { return env[k] }
	goos = os
	t.Cleanup(func() { start, getenv, goos = oldStart, oldEnv, oldOS })
	return &got
}

func TestOpenRunsThePlatformOpener(t *testing.T) {
	link := "https://app.lyngbak.com/checkout/abc"
	for _, tc := range []struct {
		os   string
		want []string
	}{
		{"darwin", []string{"open", link}},
		{"windows", []string{"rundll32", "url.dll,FileProtocolHandler", link}},
		{"linux", []string{"xdg-open", link}},
	} {
		got := stub(t, tc.os, nil)
		if err := Open(link); err != nil {
			t.Fatalf("%s: %v", tc.os, err)
		}
		if !reflect.DeepEqual(*got, tc.want) {
			t.Errorf("%s: ran %v, want %v", tc.os, *got, tc.want)
		}
	}
}

func TestOpenRefusesWhatIsNotAWebLink(t *testing.T) {
	for _, link := range []string{"file:///etc/passwd", "javascript:alert(1)", "-a Calculator", "https://", ""} {
		got := stub(t, "darwin", nil)
		if err := Open(link); err == nil {
			t.Errorf("Open(%q) succeeded", link)
		}
		if len(*got) != 0 {
			t.Errorf("Open(%q) ran %v", link, *got)
		}
	}
}

func TestAvailable(t *testing.T) {
	for _, tc := range []struct {
		os   string
		env  map[string]string
		want bool
	}{
		{"darwin", nil, true},
		{"darwin", map[string]string{"SSH_CONNECTION": "x"}, false},
		{"windows", nil, true},
		{"linux", nil, false},
		{"linux", map[string]string{"DISPLAY": ":0"}, true},
		{"linux", map[string]string{"WAYLAND_DISPLAY": "wayland-0"}, true},
	} {
		stub(t, tc.os, tc.env)
		if got := Available(); got != tc.want {
			t.Errorf("%s %v: Available() = %v, want %v", tc.os, tc.env, got, tc.want)
		}
	}
}
