// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package ui

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"golang.org/x/term"
)

func Enabled(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok || os.Getenv("NO_COLOR") != "" {
		return false
	}
	if v := os.Getenv("CLICOLOR_FORCE"); v != "" && v != "0" {
		return true
	}
	if os.Getenv("TERM") == "dumb" {
		return false
	}
	return term.IsTerminal(int(f.Fd()))
}

type color struct {
	dark, light   string
	dark8, light8 int
}

var (
	accent = color{"a58bd0", "5e3a85", 140, 97}
	green  = color{"22c55e", "15803d", 41, 28}
	yellow = color{"e5c07b", "a16207", 179, 136}
	red    = color{"f87171", "b91c1c", 203, 124}
)

func (c color) sgr() string {
	hex, idx := c.dark, c.dark8
	if lightBackground() {
		hex, idx = c.light, c.light8
	}
	if trueColor() {
		r, _ := strconv.ParseUint(hex[0:2], 16, 8)
		g, _ := strconv.ParseUint(hex[2:4], 16, 8)
		b, _ := strconv.ParseUint(hex[4:6], 16, 8)
		return fmt.Sprintf("38;2;%d;%d;%d", r, g, b)
	}
	return fmt.Sprintf("38;5;%d", idx)
}

func trueColor() bool {
	v := strings.ToLower(os.Getenv("COLORTERM"))
	return v == "truecolor" || v == "24bit"
}

func lightBackground() bool {
	v := os.Getenv("COLORFGBG")
	i := strings.LastIndex(v, ";")
	if i < 0 {
		return false
	}
	bg, err := strconv.Atoi(v[i+1:])
	return err == nil && (bg == 7 || bg >= 9 && bg <= 15)
}

func paint(w io.Writer, codes, s string) string {
	if s == "" || !Enabled(w) {
		return s
	}
	return "\x1b[" + codes + "m" + s + "\x1b[0m"
}

func Accent(w io.Writer, s string) string     { return paint(w, accent.sgr(), s) }
func AccentBold(w io.Writer, s string) string { return paint(w, "1;"+accent.sgr(), s) }
func Bold(w io.Writer, s string) string       { return paint(w, "1", s) }
func Dim(w io.Writer, s string) string        { return paint(w, "2", s) }
func Green(w io.Writer, s string) string      { return paint(w, green.sgr(), s) }
func Yellow(w io.Writer, s string) string     { return paint(w, yellow.sgr(), s) }
func Red(w io.Writer, s string) string        { return paint(w, red.sgr(), s) }
func RedBold(w io.Writer, s string) string    { return paint(w, "1;"+red.sgr(), s) }

func Check(w io.Writer) string {
	if !Enabled(w) {
		return ""
	}
	return Green(w, "✓") + " "
}

func Question(w io.Writer, prompt string) string {
	if !Enabled(w) {
		return prompt
	}
	return Accent(w, "?") + " " + Bold(w, prompt)
}

func Status(w io.Writer, s string) string {
	if !Enabled(w) || strings.TrimSpace(s) == "" || s == "-" {
		return s
	}
	var dot string
	switch statusClass(s) {
	case classLive:
		dot = Green(w, "●")
	case classBusy:
		dot = Accent(w, "●")
	case classTrouble:
		dot = Red(w, "●")
	default:
		dot = Dim(w, "●")
	}
	return dot + " " + s
}

const (
	classIdle = iota
	classLive
	classBusy
	classTrouble
)

func statusClass(s string) int {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "running", "live", "active", "ready", "healthy", "succeeded", "success", "successful",
		"deployed", "completed", "complete", "up", "available", "valid", "verified", "enabled",
		"connected", "issued", "online", "paid", "ok":
		return classLive
	case "failed", "failure", "error", "errored", "problem", "blocked", "crashed", "crashloopbackoff",
		"unhealthy", "invalid", "rejected", "expired", "offline", "unpaid", "overdue":
		return classTrouble
	case "stopped", "sleeping", "disabled", "paused", "suspended", "cancelled", "canceled",
		"deleted", "inactive", "none", "idle", "unknown", "terminated":
		return classIdle
	}
	return classBusy
}
