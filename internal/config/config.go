// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

// Package config owns the CLI's global settings file. It sits next to the
// credentials file (same directory, so a dev build gets its own) and never
// holds a secret.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const (
	fileName = "config"
	dirPerm  = 0o700
	filePerm = 0o600
)

// Config is the persisted global configuration.
type Config struct {
	// Workspace is the pinned workspace UUID sent as X-Workspace-Id.
	Workspace string `json:"workspace,omitempty"`
	// WorkspaceName is the pinned workspace's name, for display only.
	WorkspaceName string `json:"workspace_name,omitempty"`
	// TokenWorkspace is set when the stored token is a workspace token: the
	// one workspace it can act in. Cleared on logout with the token.
	TokenWorkspace string `json:"token_workspace,omitempty"`
	// Projects holds the default project of each workspace, keyed by
	// lower-cased workspace UUID.
	Projects map[string]DefaultProject `json:"projects,omitempty"`
}

// DefaultProject is a workspace's default project.
type DefaultProject struct {
	UUID string `json:"uuid"`
	Name string `json:"name"`
}

// Path returns the config file path.
func Path() (string, error) {
	dir, err := credentials.Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, fileName), nil
}

// Load reads the config file; an absent file is an empty Config.
func Load() (*Config, error) {
	path, err := Path()
	if err != nil {
		return nil, exit.Wrap(exit.CodeGeneral, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return &Config{}, nil
		}
		return nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("read config: %w", err))
	}
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("parse config %s (fix or delete it): %w", path, err))
	}
	return &c, nil
}

// Save writes c atomically with 0600 perms in a 0700 directory.
func Save(c *Config) error {
	if c == nil {
		return exit.New(exit.CodeGeneral, "nil config")
	}
	path, err := Path()
	if err != nil {
		return exit.Wrap(exit.CodeGeneral, err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return exit.Wrap(exit.CodeGeneral, fmt.Errorf("create config dir: %w", err))
	}
	if err := os.Chmod(dir, dirPerm); err != nil {
		return exit.Wrap(exit.CodeGeneral, fmt.Errorf("tighten config dir perms: %w", err))
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return exit.Wrap(exit.CodeGeneral, fmt.Errorf("encode config: %w", err))
	}
	tmp, err := os.CreateTemp(dir, ".config-*")
	if err != nil {
		return exit.Wrap(exit.CodeGeneral, fmt.Errorf("create tmp file: %w", err))
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(filePerm); err != nil {
		tmp.Close()
		return exit.Wrap(exit.CodeGeneral, fmt.Errorf("chmod tmp: %w", err))
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return exit.Wrap(exit.CodeGeneral, fmt.Errorf("write tmp: %w", err))
	}
	if err := tmp.Close(); err != nil {
		return exit.Wrap(exit.CodeGeneral, fmt.Errorf("close tmp: %w", err))
	}
	if err := os.Rename(tmpName, path); err != nil {
		return exit.Wrap(exit.CodeGeneral, fmt.Errorf("rename tmp: %w", err))
	}
	return nil
}
