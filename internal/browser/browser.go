// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package browser

import (
	"errors"
	"net/url"
	"os"
	"os/exec"
	"runtime"
)

var start = func(name string, args ...string) error {
	return exec.Command(name, args...).Start()
}

var getenv = os.Getenv

var goos = runtime.GOOS

func Available() bool {
	switch goos {
	case "darwin", "windows":
		return getenv("SSH_CONNECTION") == ""
	default:
		return getenv("DISPLAY") != "" || getenv("WAYLAND_DISPLAY") != ""
	}
}

func Open(link string) error {
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return errors.New("not a web link: " + link)
	}
	switch goos {
	case "darwin":
		return start("open", u.String())
	case "windows":
		return start("rundll32", "url.dll,FileProtocolHandler", u.String())
	default:
		return start("xdg-open", u.String())
	}
}
