// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

// Package sshkeys discovers local SSH public keys, compares them for
// equality (ignoring the trailing comment), and can generate a new key
// on explicit request. Commands depend on the Source interface so tests
// inject a fake and never read real ~/.ssh.
//
// Only public keys (.pub) are ever read here. The private key is never
// touched, logged, or transmitted.
package sshkeys

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// PubKey is a parsed SSH public key. Content is the full OpenSSH line
// ("<type> <body> [comment]"); Body is the base64 middle field used for
// equality.
type PubKey struct {
	Path    string
	Content string
	Type    string
	Body    string
	Comment string
}

// Source discovers and generates local SSH public keys.
type Source interface {
	Discover(sshDir string) ([]PubKey, error)
	Generate(ctx context.Context, path string) (PubKey, error)
}

// New returns a Source backed by the real filesystem and ssh-keygen.
func New() Source { return &realSource{} }

type realSource struct{}

// preferredOrder surfaces the conventional default key names first.
var preferredOrder = []string{"id_ed25519.pub", "id_rsa.pub", "id_ecdsa.pub"}

// DefaultDir returns the user's ~/.ssh directory.
func DefaultDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", exit.Wrap(exit.CodeGeneral, fmt.Errorf("locate home directory: %w", err))
	}
	return filepath.Join(home, ".ssh"), nil
}

// Parse splits an OpenSSH public-key line into type / body / comment.
func Parse(content, path string) PubKey {
	content = strings.TrimSpace(content)
	fields := strings.Fields(content)
	k := PubKey{Path: path, Content: content}
	if len(fields) >= 1 {
		k.Type = fields[0]
	}
	if len(fields) >= 2 {
		k.Body = fields[1]
	}
	if len(fields) >= 3 {
		k.Comment = strings.Join(fields[2:], " ")
	}
	return k
}

// SameKey reports whether two public keys are the same key, ignoring the
// comment field (comments differ across machines/users, so comparing the
// full string would register duplicates).
func SameKey(a, b PubKey) bool {
	return a.Type == b.Type && a.Body != "" && a.Body == b.Body
}

func (s *realSource) Discover(sshDir string) ([]PubKey, error) {
	entries, err := os.ReadDir(sshDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil // no ~/.ssh yet; caller treats as "zero keys"
		}
		return nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("read %s: %w", sshDir, err))
	}
	var keys []PubKey
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".pub") {
			continue
		}
		path := filepath.Join(sshDir, e.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			continue // unreadable .pub; skip rather than fail discovery
		}
		k := Parse(string(data), path)
		if k.Type == "" || k.Body == "" {
			continue
		}
		keys = append(keys, k)
	}
	sortByPreference(keys)
	return keys, nil
}

func (s *realSource) Generate(ctx context.Context, path string) (PubKey, error) {
	cmd := exec.CommandContext(ctx, "ssh-keygen", "-t", "ed25519", "-f", path, "-N", "", "-C", "lyngbak-cli")
	if out, err := cmd.CombinedOutput(); err != nil {
		if _, lookErr := exec.LookPath("ssh-keygen"); lookErr != nil {
			return PubKey{}, exit.New(exit.CodeGeneral, "ssh-keygen not found on PATH; generate a key manually with: ssh-keygen -t ed25519")
		}
		return PubKey{}, exit.Wrap(exit.CodeGeneral, fmt.Errorf("ssh-keygen: %w (%s)", err, strings.TrimSpace(string(out))))
	}
	pubPath := path + ".pub"
	data, err := os.ReadFile(pubPath)
	if err != nil {
		return PubKey{}, exit.Wrap(exit.CodeGeneral, fmt.Errorf("read generated key %s: %w", pubPath, err))
	}
	return Parse(string(data), pubPath), nil
}

// sortByPreference orders keys so the conventional default names come
// first (ed25519, then rsa, then ecdsa), and the rest alphabetically.
func sortByPreference(keys []PubKey) {
	rank := func(name string) int {
		for i, p := range preferredOrder {
			if name == p {
				return i
			}
		}
		return len(preferredOrder)
	}
	sort.SliceStable(keys, func(i, j int) bool {
		ri, rj := rank(filepath.Base(keys[i].Path)), rank(filepath.Base(keys[j].Path))
		if ri != rj {
			return ri < rj
		}
		return keys[i].Path < keys[j].Path
	})
}
