// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

// Package credentials owns the on-disk Lyngbak credential file. The file
// is JSON with 0600 perms under a 0700 parent directory.
package credentials

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/envvar"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const (
	dirName  = "lyngbak"
	fileName = "credentials"
	dirPerm  = 0o700
	filePerm = 0o600
)

// Credentials is the persisted shape of the local auth state.
// ExpiresAt and IssuedByLogin are set when the browser login minted the
// token; RefreshToken stays reserved.
type Credentials struct {
	AccessToken   string    `json:"access_token"`
	RefreshToken  string    `json:"refresh_token,omitempty"`
	ExpiresAt     time.Time `json:"expires_at,omitempty"`
	SavedAt       time.Time `json:"saved_at"`
	IssuedByLogin bool      `json:"issued_by_login,omitempty"`
	// FromEnv is set when the token came from $LYNGBAK_API_TOKEN rather
	// than the file; it is never persisted.
	FromEnv bool `json:"-"`
}

// EnvToken names the environment variable that authenticates every
// command without a stored credential (CI and scripts).
const EnvToken = "LYNGBAK_API_TOKEN"

// FromEnv reports whether $LYNGBAK_API_TOKEN supplies the token.
func FromEnv() bool { return envvar.Get(EnvToken) != "" }

// Path returns the platform-appropriate credentials file path.
//
//	Unix:    $XDG_CONFIG_HOME/lyngbak/credentials, falling back to ~/.config/lyngbak/credentials.
//	Windows: %AppData%\lyngbak\credentials, falling back to %USERPROFILE%\AppData\Roaming\lyngbak\credentials.
//
// A build whose API base URL is not production keeps its credentials in
// lyngbak-<host>/ instead, so it can never read (and send) a production token.
func Path() (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, fileName), nil
}

// Dir is the CLI's own directory for this API base URL; the global config
// file lives next to the credentials file in it.
func Dir() (string, error) {
	sub, err := dirFor(api.DefaultBaseURL)
	if err != nil {
		return "", err
	}
	dir, err := configDir()
	if err != nil {
		return "", fmt.Errorf("resolve config dir: %w", err)
	}
	return filepath.Join(dir, sub), nil
}

// dirFor names the credentials directory for an API base URL. A base URL
// that isn't https is refused unless it points at the local machine.
func dirFor(baseURL string) (string, error) {
	if baseURL == api.ProductionBaseURL {
		return dirName, nil
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid API base URL %q", baseURL)
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1":
	default:
		if u.Scheme != "https" {
			return "", fmt.Errorf("refusing to use credentials with a non-https API base URL %q", baseURL)
		}
	}
	return dirName + "-" + strings.NewReplacer(":", "_", "[", "", "]", "").Replace(u.Host), nil
}

func configDir() (string, error) {
	if runtime.GOOS == "windows" {
		if app := os.Getenv("APPDATA"); app != "" {
			return app, nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "AppData", "Roaming"), nil
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return xdg, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config"), nil
}

// Load returns $LYNGBAK_API_TOKEN when it is set, else reads the
// credentials file. If the file is absent, returns an *exit.Error with
// CodeAuthRequired that callers can surface verbatim. Other I/O failures
// return CodeGeneral.
func Load() (*Credentials, error) {
	if t := envvar.Get(EnvToken); t != "" {
		return &Credentials{AccessToken: t, FromEnv: true}, nil
	}
	return LoadFile()
}

func LoadFile() (*Credentials, error) {
	path, err := Path()
	if err != nil {
		return nil, exit.Wrap(exit.CodeGeneral, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, exit.New(exit.CodeAuthRequired, "not logged in; run `lyngbak login`, or set $"+EnvToken)
		}
		return nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("read credentials: %w", err))
	}
	var c Credentials
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("parse credentials: %w", err))
	}
	return &c, nil
}

// Save writes c atomically (tmp file + rename) with 0600 perms and a
// 0700 parent dir. Returns *exit.Error with CodeGeneral on any I/O
// failure. The token string is never included in the returned error.
func Save(c *Credentials) error {
	if c == nil {
		return exit.New(exit.CodeGeneral, "nil credentials")
	}
	path, err := Path()
	if err != nil {
		return exit.Wrap(exit.CodeGeneral, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		return exit.Wrap(exit.CodeGeneral, fmt.Errorf("create config dir: %w", err))
	}
	// MkdirAll only applies dirPerm on creation. If the dir already
	// existed with looser perms (e.g. ~/.config/lyngbak pre-created by
	// another tool at 0755), narrow it now so the documented 0700
	// guarantee holds for the lyngbak-owned subdir.
	if err := os.Chmod(filepath.Dir(path), dirPerm); err != nil {
		return exit.Wrap(exit.CodeGeneral, fmt.Errorf("tighten config dir perms: %w", err))
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return exit.Wrap(exit.CodeGeneral, fmt.Errorf("encode credentials: %w", err))
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".credentials-*")
	if err != nil {
		return exit.Wrap(exit.CodeGeneral, fmt.Errorf("create tmp file: %w", err))
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // best-effort cleanup if rename below fails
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

// Delete removes the credentials file if present. It returns nil when
// the file is already absent.
func Delete() error {
	path, err := Path()
	if err != nil {
		return exit.Wrap(exit.CodeGeneral, err)
	}
	if err := os.Remove(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return exit.Wrap(exit.CodeGeneral, fmt.Errorf("remove credentials: %w", err))
	}
	return nil
}
