// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

// Package locallink owns the project-local link file (.lyngbak.yaml).
// `lyngbak link` writes it at the repository root; commands find it by walking up from the working
// directory and use its app and workspace when none is given.
package locallink

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// FileName is the link file's name.
const FileName = ".lyngbak.yaml"

const header = "# Written by `lyngbak link`. Commit it to share this target with your team.\n"

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Link is a directory's target. The IDs are authoritative; the names are
// for display and go stale after a rename until the next `lyngbak link`.
type Link struct {
	App         string `yaml:"app"`
	AppID       string `yaml:"app_id"`
	Workspace   string `yaml:"workspace"`
	WorkspaceID string `yaml:"workspace_id"`
}

// maxSize caps the read: the file comes from the repository, so it is
// untrusted input.
const maxSize = 64 << 10

// BrokenError is a link file that exists but can't be used. `lyngbak link`
// tolerates it so it can rewrite the file.
type BrokenError struct {
	Path   string
	Reason string
}

func (e *BrokenError) Error() string {
	return fmt.Sprintf("%s: %s; fix it, or re-create it with `lyngbak link APP`", e.Path, e.Reason)
}

// Find looks for the link file in dir and each parent up to the
// repository root (the first directory holding .git, a directory or a
// worktree's file). Outside a repository there is no link: `lyngbak link`
// only writes at a repository root, and a file in $HOME or /tmp must not
// apply to every directory below it. The closest file wins.
func Find(dir string) (string, *Link, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("resolve directory: %w", err))
	}
	found := ""
	for {
		if found == "" {
			path := filepath.Join(dir, FileName)
			if _, err := os.Lstat(path); err == nil {
				found = path
			} else if !errors.Is(err, fs.ErrNotExist) {
				return "", nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("read %s: %w", path, err))
			}
		}
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			if found == "" {
				return "", nil, nil
			}
			l, err := load(found)
			if err != nil {
				return "", nil, err
			}
			return found, l, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", nil, nil
		}
		dir = parent
	}
}

// load reads a link file: a regular file (not a symlink or device) of at
// most maxSize bytes.
func load(path string) (*Link, error) {
	broken := func(reason string) error {
		return exit.Wrap(exit.CodeUsage, &BrokenError{Path: path, Reason: reason})
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("read %s: %w", path, err))
	}
	if !info.Mode().IsRegular() {
		return nil, broken("not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("read %s: %w", path, err))
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		return nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("read %s: %w", path, err))
	}
	if len(data) > maxSize {
		return nil, broken("larger than 64 KiB")
	}
	l, err := parse(data)
	if err != nil {
		return nil, broken(err.Error())
	}
	return l, nil
}

func parse(data []byte) (*Link, error) {
	var l Link
	if err := yaml.Unmarshal(data, &l); err != nil {
		return nil, errors.New("not valid YAML")
	}
	l.AppID = strings.TrimSpace(l.AppID)
	l.WorkspaceID = strings.ToLower(strings.TrimSpace(l.WorkspaceID))
	switch {
	case l.AppID == "":
		return nil, errors.New("app_id is missing")
	case !uuidPattern.MatchString(l.AppID):
		return nil, fmt.Errorf("app_id %q is not a UUID", l.AppID)
	case l.WorkspaceID == "":
		return nil, errors.New("workspace_id is missing")
	case !uuidPattern.MatchString(l.WorkspaceID):
		return nil, fmt.Errorf("workspace_id %q is not a UUID", l.WorkspaceID)
	}
	return &l, nil
}

// Write saves l as dir/.lyngbak.yaml and returns the path. The file is
// replaced atomically.
func Write(dir string, l Link) (string, error) {
	body, err := yaml.Marshal(l)
	if err != nil {
		return "", exit.Wrap(exit.CodeGeneral, fmt.Errorf("encode %s: %w", FileName, err))
	}
	data := append([]byte(header), body...)
	path := filepath.Join(dir, FileName)
	tmp, err := os.CreateTemp(dir, FileName+".*")
	if err != nil {
		return "", exit.Wrap(exit.CodeGeneral, fmt.Errorf("write %s: %w", path, err))
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return "", exit.Wrap(exit.CodeGeneral, fmt.Errorf("write %s: %w", path, err))
	}
	if err := tmp.Close(); err != nil {
		return "", exit.Wrap(exit.CodeGeneral, fmt.Errorf("write %s: %w", path, err))
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return "", exit.Wrap(exit.CodeGeneral, fmt.Errorf("write %s: %w", path, err))
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", exit.Wrap(exit.CodeGeneral, fmt.Errorf("write %s: %w", path, err))
	}
	return path, nil
}

// Equal reports whether the file at path already holds l, so re-linking
// can skip a rewrite.
func Equal(path string, l Link) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	body, err := yaml.Marshal(l)
	if err != nil {
		return false
	}
	return bytes.Equal(data, append([]byte(header), body...))
}
