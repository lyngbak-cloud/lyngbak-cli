// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"golang.org/x/term"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/target"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/ui"
)

// readSecretFrom prompts on errOut and reads one secret value from in.
// When in is an *os.File whose fd is a TTY, the input is hidden via
// term.ReadPassword. Otherwise it reads a single line; so
// `echo X | lyngbak login` works in non-interactive contexts and tests
// can inject a strings.Reader.
//
// The returned string is NOT trimmed; trimming lives at the call site
// so the rule is enforced in exactly one place.
func readSecretFrom(in io.Reader, errOut io.Writer) (string, error) {
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fmt.Fprint(errOut, ui.Question(errOut, "Paste your Lyngbak API token:")+" ")
		b, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(errOut)
		if err != nil {
			return "", fmt.Errorf("read secret: %w", err)
		}
		return string(b), nil
	}
	// Defensive cap; a real token is < 200 bytes; 8 KiB is generous.
	// Without this, a pathological multi-MB unterminated stdin could OOM.
	line, err := bufio.NewReader(io.LimitReader(in, 8<<10)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read stdin: %w", err)
	}
	return line, nil
}

// selectFromList lets the user choose one Choice and returns its ID. It
// is the cli layer's implementation of target.Picker: terminal I/O lives
// here, while the target resolver owns the precedence-chain logic. The
// menu renders to errOut so stdout stays pipeable, and item 1 is the
// default in both modes.
//
// On a real terminal it presents an interactive ↑/↓ picker (Enter selects
// the highlighted item, which starts on item 1; Esc / Ctrl-C cancels). In
// a non-interactive context (pipe / CI), or if raw mode can't be entered,
// it falls back to a numbered prompt where Enter on an empty line picks
// item 1.
func selectFromList(promptText string, choices []target.Choice, in io.Reader, errOut io.Writer) (string, error) {
	if len(choices) == 0 {
		return "", exit.New(exit.CodeUsage, "no choices to select from")
	}
	if id, ok := answers.next(promptText, func(id string) bool { return choiceLabel(choices, id) != "" }); ok {
		fmt.Fprintf(errOut, "%s %s\n", promptText, choiceLabel(choices, id))
		answers.record(promptText, id)
		return id, nil
	}
	id, err := askFromList(promptText, choices, in, errOut)
	if err == nil {
		answers.record(promptText, id)
	}
	return id, err
}

func choiceLabel(choices []target.Choice, id string) string {
	for _, c := range choices {
		if c.ID == id {
			return c.Label
		}
	}
	return ""
}

func askFromList(promptText string, choices []target.Choice, in io.Reader, errOut io.Writer) (string, error) {
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		if id, err, ok := selectArrows(promptText, choices, f, errOut); ok {
			return id, err
		}
		// raw mode unavailable; fall through to the numbered prompt.
	}
	return selectNumbered(promptText, choices, in, errOut)
}

// selectNumbered is the non-interactive fallback: a numbered list read as
// a single line. Empty input selects item 1 (the default); a non-numeric
// or out-of-range entry is a CodeUsage error.
func selectNumbered(promptText string, choices []target.Choice, in io.Reader, errOut io.Writer) (string, error) {
	fmt.Fprintln(errOut, ui.Question(errOut, promptText))
	for i, c := range choices {
		fmt.Fprintf(errOut, "  %d) %s\n", i+1, c.Label)
	}
	fmt.Fprintf(errOut, "Choose [1-%d] (default 1): ", len(choices))

	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", exit.Wrap(exit.CodeGeneral, fmt.Errorf("read selection: %w", err))
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return choices[0].ID, nil // default to item 1
	}
	n, err := strconv.Atoi(line)
	if err != nil || n < 1 || n > len(choices) {
		return "", exit.New(exit.CodeUsage, fmt.Sprintf("invalid selection %q; expected a number 1..%d", line, len(choices)))
	}
	return choices[n-1].ID, nil
}

// selectArrows presents a raw-mode ↑/↓ picker. It returns ok=false (with
// no error) when raw mode cannot be entered, so the caller can fall back
// to the numbered prompt. j/k mirror ↓/↑; Enter selects; Esc or Ctrl-C
// cancels (CodeCancelled). The highlighted row starts on item 1.
func selectArrows(promptText string, choices []target.Choice, f *os.File, errOut io.Writer) (string, error, bool) {
	fd := int(f.Fd())
	oldState, err := term.MakeRaw(fd)
	if err != nil {
		return "", nil, false
	}
	defer func() { _ = term.Restore(fd, oldState) }()

	sel, offset := 0, 0
	width, height := pickerSize(f, errOut)
	visible := min(len(choices), max(height-3, 3))
	lines := 0
	render := func() {
		offset = pickerOffset(sel, offset, visible)
		rows := pickerRows(choices, sel, offset, visible, width)
		for i, r := range rows {
			switch {
			case i == sel-offset:
				r = ui.AccentBold(errOut, r[:1]) + ui.Accent(errOut, r[1:])
			case i >= visible:
				r = ui.Dim(errOut, r)
			}
			fmt.Fprintf(errOut, "\r\x1b[K%s\r\n", r)
		}
		lines = len(rows)
	}
	fmt.Fprintf(errOut, "%s\r\n", ui.Question(errOut, promptText))
	render()

	buf := make([]byte, 4)
	for {
		n, err := f.Read(buf)
		if err != nil {
			fmt.Fprint(errOut, "\r\n")
			return "", exit.Wrap(exit.CodeGeneral, fmt.Errorf("read selection: %w", err)), true
		}
		if n == 0 {
			continue
		}
		switch {
		case buf[0] == 3, buf[0] == 27 && n == 1: // Ctrl-C, or bare Esc
			fmt.Fprint(errOut, "\r\n")
			return "", exit.New(exit.CodeCancelled, "selection cancelled"), true
		case buf[0] == '\r', buf[0] == '\n':
			fmt.Fprint(errOut, "\r\n")
			return choices[sel].ID, nil, true
		case buf[0] == 27 && n >= 3 && buf[1] == '[': // arrow escape sequence
			if buf[2] == 'A' && sel > 0 {
				sel--
			} else if buf[2] == 'B' && sel < len(choices)-1 {
				sel++
			}
		case buf[0] == 'k' && sel > 0:
			sel--
		case buf[0] == 'j' && sel < len(choices)-1:
			sel++
		}
		fmt.Fprintf(errOut, "\x1b[%dA", lines) // move cursor back to first row
		render()
	}
}

func pickerSize(in *os.File, out io.Writer) (width, height int) {
	if f, ok := out.(*os.File); ok {
		if w, h, err := term.GetSize(int(f.Fd())); err == nil && w > 0 && h > 0 {
			return w, h
		}
	}
	if w, h, err := term.GetSize(int(in.Fd())); err == nil && w > 0 && h > 0 {
		return w, h
	}
	return 80, 24
}

func pickerOffset(sel, offset, visible int) int {
	switch {
	case sel < offset:
		return sel
	case sel >= offset+visible:
		return sel - visible + 1
	}
	return offset
}

func pickerRows(choices []target.Choice, sel, offset, visible, width int) []string {
	rows := make([]string, 0, visible+1)
	for i := offset; i < offset+visible && i < len(choices); i++ {
		mark := "  "
		if i == sel {
			mark = "> "
		}
		rows = append(rows, fitWidth(mark+choices[i].Label, width-1))
	}
	if visible < len(choices) {
		rows = append(rows, fitWidth(fmt.Sprintf("  (%d of %d, ↑/↓ to scroll)", sel+1, len(choices)), width-1))
	}
	return rows
}

func fitWidth(s string, width int) string {
	r := []rune(s)
	if width < 2 || len(r) <= width {
		return s
	}
	return string(r[:width-1]) + "…"
}

// stdinPicker adapts selectFromList to target.Picker, bound to the
// process stdin/stderr. Wire it into a target.Spec.Prompt field so the
// resolver's TTY layer renders through the cli prompt code.
func stdinPicker(promptText string, choices []target.Choice) (string, error) {
	return selectFromList(promptText, choices, os.Stdin, os.Stderr)
}

// isTTY reports whether in is a terminal; used to gate interactive
// prompts (pickers, confirmations) so they never hang or guess in a
// non-interactive (pipe / CI) context.
func isTTY(in io.Reader) bool {
	f, ok := in.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

func isTerminalWriter(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd()))
}

// confirm asks a yes/no question on errOut and reads one line from in.
// y/yes/n/no are matched case-insensitively; an empty line takes
// defaultYes. The prompt suffix reflects the default ([Y/n] or [y/N]).
// Callers must only invoke this in a TTY context (check term.IsTerminal);
// in non-interactive contexts the answer defaults silently to defaultYes
// on EOF, so guard the call site.
func confirm(promptText string, defaultYes bool, in io.Reader, errOut io.Writer) (bool, error) {
	suffix := "[y/N]"
	if defaultYes {
		suffix = "[Y/n]"
	}
	if _, ok := answers.next(promptText, func(v string) bool { return v == "y" }); ok {
		fmt.Fprintf(errOut, "%s %s y (answered before the checkout)\n", promptText, suffix)
		answers.record(promptText, "y")
		return true, nil
	}
	ok, err := askConfirm(promptText, suffix, defaultYes, in, errOut)
	if err == nil {
		answers.record(promptText, map[bool]string{true: "y", false: "n"}[ok])
	}
	return ok, err
}

func askConfirm(promptText, suffix string, defaultYes bool, in io.Reader, errOut io.Writer) (bool, error) {
	fmt.Fprintf(errOut, "%s %s ", ui.Question(errOut, promptText), ui.Dim(errOut, suffix))
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, exit.Wrap(exit.CodeGeneral, fmt.Errorf("read confirmation: %w", err))
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "":
		return defaultYes, nil
	case "y", "yes":
		return true, nil
	case "n", "no":
		return false, nil
	default:
		return false, nil
	}
}
