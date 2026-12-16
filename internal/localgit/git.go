// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

// Package localgit is a thin, testable wrapper over the local `git`
// binary, exposing exactly the operations the deploy / link commands
// need. Commands depend on the Git interface (not os/exec directly) so
// tests inject a fake and never shell out.
package localgit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// Git is the set of git operations link/deploy require. RemoteURL returns
// ("", nil) when the named remote does not exist (absence is not an
// error). Push streams the subprocess output to the given writers.
type Git interface {
	IsRepo(ctx context.Context) (bool, error)
	HasCommits(ctx context.Context) (bool, error)
	CurrentBranch(ctx context.Context) (string, error)
	IsDirty(ctx context.Context, ignoreUntracked ...string) (bool, error)
	Init(ctx context.Context) error
	RemoteURL(ctx context.Context, name string) (string, error)
	SetRemoteURL(ctx context.Context, name, url string) error
	Push(ctx context.Context, remote, refspec string, stdout, stderr io.Writer) error
	TopLevel(ctx context.Context) (string, error)
	// ListFiles answers the files under dir that git would commit: tracked and
	// untracked, minus what .gitignore excludes, as paths relative to dir.
	// Symlinks are left out.
	// ok is false when dir is not inside a git work tree.
	ListFiles(ctx context.Context, dir string) (files []File, ok bool, err error)
}

type File struct {
	Path       string
	Executable bool
}

// New returns a Git backed by the real `git` binary, running in the
// process working directory.
func New() Git { return &realGit{} }

type realGit struct {
	dir string // empty = process cwd; set in tests
}

// run executes git with the given args, capturing stdout. It distinguishes
// "git ran and exited non-zero" (returned as ranNonZero=true) from "git
// could not be executed" (binary missing / OS error), which is wrapped as
// a CodeGeneral error.
func (g *realGit) run(ctx context.Context, args ...string) (stdout string, ranNonZero bool, err error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = g.dir
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	runErr := cmd.Run()
	if runErr != nil {
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			return out.String(), true, nil
		}
		if errors.Is(runErr, exec.ErrNotFound) {
			return "", false, exit.New(exit.CodeGeneral, "git not found on PATH; install git to deploy")
		}
		return "", false, exit.Wrap(exit.CodeGeneral, fmt.Errorf("run git: %w", runErr))
	}
	return out.String(), false, nil
}

func (g *realGit) IsRepo(ctx context.Context) (bool, error) {
	out, nonZero, err := g.run(ctx, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		return false, err
	}
	if nonZero {
		return false, nil
	}
	return strings.TrimSpace(out) == "true", nil
}

func (g *realGit) HasCommits(ctx context.Context) (bool, error) {
	_, nonZero, err := g.run(ctx, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return false, err
	}
	return !nonZero, nil
}

func (g *realGit) CurrentBranch(ctx context.Context) (string, error) {
	out, nonZero, err := g.run(ctx, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", err
	}
	if nonZero {
		return "", exit.New(exit.CodeUsage, "could not determine the current branch")
	}
	return strings.TrimSpace(out), nil
}

func (g *realGit) IsDirty(ctx context.Context, ignoreUntracked ...string) (bool, error) {
	out, nonZero, err := g.run(ctx, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	if nonZero {
		return false, nil
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		path, untracked := strings.CutPrefix(line, "?? ")
		if !untracked || !slices.Contains(ignoreUntracked, path) {
			return true, nil
		}
	}
	return false, nil
}

func (g *realGit) Init(ctx context.Context) error {
	_, nonZero, err := g.run(ctx, "init", "-q")
	if err != nil {
		return err
	}
	if nonZero {
		return exit.New(exit.CodeGeneral, "git init failed")
	}
	return nil
}

func (g *realGit) RemoteURL(ctx context.Context, name string) (string, error) {
	out, nonZero, err := g.run(ctx, "remote", "get-url", name)
	if err != nil {
		return "", err
	}
	if nonZero {
		return "", nil
	}
	return strings.TrimSpace(out), nil
}

func (g *realGit) TopLevel(ctx context.Context) (string, error) {
	out, nonZero, err := g.run(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	if nonZero {
		return "", exit.New(exit.CodeUsage, "not inside a git repository")
	}
	return strings.TrimSpace(out), nil
}

func (g *realGit) ListFiles(ctx context.Context, dir string) ([]File, bool, error) {
	tracked, nonZero, err := g.run(ctx, "-C", dir, "ls-files", "-z", "--cached", "--stage")
	if err != nil || nonZero {
		return nil, false, err
	}
	untracked, nonZero, err := g.run(ctx, "-C", dir, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil || nonZero {
		return nil, false, err
	}
	files := []File{}
	seen := map[string]bool{}
	for _, entry := range splitNUL(tracked) {
		info, path, ok := strings.Cut(entry, "\t")
		if !ok || seen[path] {
			continue
		}
		seen[path] = true
		if mode, _, _ := strings.Cut(info, " "); mode != "120000" {
			files = append(files, File{Path: path, Executable: mode == "100755"})
		}
	}
	for _, path := range splitNUL(untracked) {
		files = append(files, File{Path: path})
	}
	return files, true, nil
}

func splitNUL(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == 0 })
}

func (g *realGit) SetRemoteURL(ctx context.Context, name, url string) error {
	// Try to update an existing remote first; if it doesn't exist, add it.
	_, nonZero, err := g.run(ctx, "remote", "set-url", name, url)
	if err != nil {
		return err
	}
	if !nonZero {
		return nil
	}
	_, nonZero, err = g.run(ctx, "remote", "add", name, url)
	if err != nil {
		return err
	}
	if nonZero {
		return exit.New(exit.CodeGeneral, "could not set git remote "+name)
	}
	return nil
}

func (g *realGit) Push(ctx context.Context, remote, refspec string, stdout, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, "git", "push", remote, refspec)
	cmd.Dir = g.dir
	cmd.Stdout = stdout // streamed live; the builder sends the build log here
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return exit.New(exit.CodeGeneral, fmt.Sprintf("git push failed (exit %d); see the output above", ee.ExitCode()))
		}
		if errors.Is(err, exec.ErrNotFound) {
			return exit.New(exit.CodeGeneral, "git not found on PATH; install git to deploy")
		}
		return exit.Wrap(exit.CodeGeneral, fmt.Errorf("run git push: %w", err))
	}
	return nil
}
