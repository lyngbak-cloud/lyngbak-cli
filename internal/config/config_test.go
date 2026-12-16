// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func tempHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("APPDATA", dir)
	} else {
		t.Setenv("XDG_CONFIG_HOME", dir)
	}
	return dir
}

func TestLoadAbsentIsEmpty(t *testing.T) {
	tempHome(t)
	c, err := Load()
	if err != nil || c == nil || c.Workspace != "" {
		t.Fatalf("Load = (%+v, %v), want empty config", c, err)
	}
}

func TestSaveLoadRoundTripAndPerms(t *testing.T) {
	home := tempHome(t)
	const ws = "019af38a-1111-7222-8333-444455556666"
	if err := Save(&Config{Workspace: ws}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	c, err := Load()
	if err != nil || c.Workspace != ws {
		t.Fatalf("Load = (%+v, %v), want workspace %s", c, err, ws)
	}
	path := filepath.Join(home, "lyngbak", "config")
	if runtime.GOOS == "windows" {
		return
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("config perms = %o, want 600", fi.Mode().Perm())
	}
	di, _ := os.Stat(filepath.Dir(path))
	if di.Mode().Perm() != 0o700 {
		t.Errorf("dir perms = %o, want 700", di.Mode().Perm())
	}
}

func TestLoadRejectsCorruptFile(t *testing.T) {
	home := tempHome(t)
	dir := filepath.Join(home, "lyngbak")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(); err == nil {
		t.Fatal("Load of a corrupt file should fail")
	}
}
