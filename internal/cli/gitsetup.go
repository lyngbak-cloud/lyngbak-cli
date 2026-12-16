// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
)

var canPrompt = isTTY

func ensureRepo(ctx context.Context, git localgit.Git, command string, in io.Reader, errOut io.Writer) error {
	repo, err := git.IsRepo(ctx)
	if err != nil || repo {
		return err
	}
	dir, err := os.Getwd()
	if err != nil {
		return exit.Wrap(exit.CodeGeneral, fmt.Errorf("current directory: %w", err))
	}
	refusal := exit.New(exit.CodeUsage, fmt.Sprintf("%s is not a git repository; run git init there (or cd to your project), commit your code, then run %s again", dir, command))
	if !canPrompt(in) {
		return refusal
	}
	ok, err := confirm(fmt.Sprintf("%s is not a git repository. Initialize one here?", dir), false, in, errOut)
	if err != nil {
		return err
	}
	if !ok {
		return refusal
	}
	if err := git.Init(ctx); err != nil {
		return err
	}
	fmt.Fprintf(errOut, "Initialized a git repository in %s.\n", dir)
	return nil
}

const pushTailBytes = 8 << 10

type tailWriter struct {
	max int
	buf []byte
}

func (w *tailWriter) Write(p []byte) (int, error) {
	w.buf = append(w.buf, p...)
	if over := len(w.buf) - w.max; over > 0 {
		w.buf = w.buf[over:]
	}
	return len(p), nil
}

func (w *tailWriter) String() string { return string(w.buf) }

var pushRefusedMarkers = []string{
	"repository not found",
	"access denied",
	"permission denied (publickey)",
	"could not read from remote repository",
}

func withPushHint(err error, output string) error {
	lower := bytes.ToLower([]byte(output))
	refused := false
	for _, m := range pushRefusedMarkers {
		if bytes.Contains(lower, []byte(m)) {
			refused = true
			break
		}
	}
	if !refused {
		return err
	}
	code := exit.CodeGeneral
	var ee *exit.Error
	if errors.As(err, &ee) {
		code = ee.Code
	}
	return exit.New(code, strings.Join([]string{
		err.Error(),
		"The git server refused the push. A just-created app's repository can take a minute to be ready, so try again shortly.",
		"If it keeps failing, ssh may be offering a key Lyngbak doesn't know: register the one it uses with --ssh-key ~/.ssh/<key>.pub (ssh -v shows which key is offered).",
	}, "\n"))
}
