// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package credentials

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// withTempHome redirects Path() into a t.TempDir() by overriding the
// per-OS config-home env var.
func withTempHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("APPDATA", dir)
	} else {
		t.Setenv("XDG_CONFIG_HOME", dir)
	}
	t.Setenv(EnvToken, "")
	return dir
}

func TestPathUsesXDGOnUnix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("not applicable on Windows")
	}
	dir := withTempHome(t)
	got, err := Path()
	if err != nil {
		t.Fatalf("Path() error: %v", err)
	}
	want := filepath.Join(dir, "lyngbak", "credentials")
	if got != want {
		t.Fatalf("Path() = %q, want %q", got, want)
	}
}

func TestSaveLoadRoundTrip(t *testing.T) {
	withTempHome(t)
	saved := time.Now().UTC().Truncate(time.Second)
	in := &Credentials{
		AccessToken: "lyngbak_live_ROUNDTRIP",
		SavedAt:     saved,
	}
	if err := Save(in); err != nil {
		t.Fatalf("Save: %v", err)
	}
	out, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if out.AccessToken != in.AccessToken {
		t.Errorf("AccessToken = %q, want %q", out.AccessToken, in.AccessToken)
	}
	if !out.SavedAt.Equal(in.SavedAt) {
		t.Errorf("SavedAt = %v, want %v", out.SavedAt, in.SavedAt)
	}
	if out.RefreshToken != "" {
		t.Errorf("RefreshToken should be empty, got %q", out.RefreshToken)
	}
	if !out.ExpiresAt.IsZero() {
		t.Errorf("ExpiresAt should be zero, got %v", out.ExpiresAt)
	}
}

func TestSaveSetsFileAndDirPerms(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX perms not enforced on Windows the same way")
	}
	withTempHome(t)
	if err := Save(&Credentials{AccessToken: "x", SavedAt: time.Now()}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	path, _ := Path()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat file: %v", err)
	}
	if mode := info.Mode().Perm(); mode != filePerm {
		t.Errorf("file mode = %o, want %o", mode, filePerm)
	}
	parent, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatalf("stat parent: %v", err)
	}
	if mode := parent.Mode().Perm(); mode != dirPerm {
		t.Errorf("parent dir mode = %o, want %o", mode, dirPerm)
	}
}

func TestLoadMissingFileReturnsAuthRequired(t *testing.T) {
	withTempHome(t)
	_, err := Load()
	if err == nil {
		t.Fatalf("Load on missing file should error")
	}
	var ee *exit.Error
	if !errors.As(err, &ee) {
		t.Fatalf("error should be *exit.Error, got %T", err)
	}
	if ee.Code != exit.CodeAuthRequired {
		t.Errorf("Code = %d, want %d", ee.Code, exit.CodeAuthRequired)
	}
	if ee.Error() == "" {
		t.Errorf("error message should not be empty")
	}
}

func TestDeleteIsIdempotent(t *testing.T) {
	withTempHome(t)
	if err := Delete(); err != nil {
		t.Fatalf("Delete on missing file: %v", err)
	}
	if err := Save(&Credentials{AccessToken: "x", SavedAt: time.Now()}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := Delete(); err != nil {
		t.Fatalf("Delete after Save: %v", err)
	}
	if err := Delete(); err != nil {
		t.Fatalf("Delete second time: %v", err)
	}
	path, _ := Path()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("file should be gone, stat err = %v", err)
	}
}

func TestOnDiskJSONShapeIsForwardCompatible(t *testing.T) {
	withTempHome(t)
	in := &Credentials{
		AccessToken:  "lyngbak_live_FWDCOMPAT",
		RefreshToken: "rt",
		ExpiresAt:    time.Now().Add(30 * time.Minute).UTC().Truncate(time.Second),
		SavedAt:      time.Now().UTC().Truncate(time.Second),
	}
	if err := Save(in); err != nil {
		t.Fatalf("Save: %v", err)
	}
	path, _ := Path()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("json decode: %v", err)
	}
	for _, k := range []string{"access_token", "refresh_token", "expires_at", "saved_at"} {
		if _, ok := parsed[k]; !ok {
			t.Errorf("field %q missing from on-disk JSON", k)
		}
	}
}

func TestDirFor(t *testing.T) {
	cases := []struct {
		baseURL, want string
		wantErr       bool
	}{
		{"https://app.lyngbak.com/api/v1", "lyngbak", false},
		{"https://staging.example.com/api/v1", "lyngbak-staging.example.com", false},
		{"https://app.lyngbak.com/api/v2", "lyngbak-app.lyngbak.com", false},
		{"http://localhost:3000/api/v1", "lyngbak-localhost_3000", false},
		{"http://[::1]:3000/api/v1", "lyngbak-__1_3000", false},
		{"http://staging.example.com/api/v1", "", true},
		{"not a url", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.baseURL, func(t *testing.T) {
			got, err := dirFor(tc.baseURL)
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Errorf("dirFor(%q) = (%q, %v), want (%q, err=%v)", tc.baseURL, got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestLoadPrefersTheEnvToken(t *testing.T) {
	withTempHome(t)
	if err := Save(&Credentials{AccessToken: "lyngbak_live_FILE"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvToken, " lyngbak_live_ENV\n")
	c, err := Load()
	if err != nil || c.AccessToken != "lyngbak_live_ENV" || !c.FromEnv || !FromEnv() {
		t.Errorf("Load = %+v %v, want the trimmed env token marked FromEnv", c, err)
	}
}

func TestWhitespaceEnvTokenFallsBackToTheFile(t *testing.T) {
	withTempHome(t)
	if err := Save(&Credentials{AccessToken: "lyngbak_live_FILE"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvToken, "  \t\n")
	c, err := Load()
	if err != nil || c.AccessToken != "lyngbak_live_FILE" || c.FromEnv || FromEnv() {
		t.Errorf("Load = %+v %v, want the stored token", c, err)
	}
}

func TestFromEnvIsNeverPersisted(t *testing.T) {
	data, err := json.Marshal(Credentials{AccessToken: "x", FromEnv: true})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(data, &m)
	for k := range m {
		if k == "FromEnv" || k == "from_env" {
			t.Errorf("FromEnv was persisted: %s", data)
		}
	}
}

func TestPathCreatesNothing(t *testing.T) {
	dir := withTempHome(t)
	if _, err := Path(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "lyngbak")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("config dir created without a reason: %v", err)
	}
}

func TestIssuedByLoginRoundTripsAndOldFilesReadAsPasted(t *testing.T) {
	withTempHome(t)
	if err := Save(&Credentials{AccessToken: "lyngbak_live_LOGIN", IssuedByLogin: true}); err != nil {
		t.Fatal(err)
	}
	c, err := LoadFile()
	if err != nil || !c.IssuedByLogin {
		t.Fatalf("LoadFile = %+v %v, want IssuedByLogin", c, err)
	}

	path, _ := Path()
	if err := os.WriteFile(path, []byte(`{"access_token":"lyngbak_live_OLD","saved_at":"2026-06-01T00:00:00Z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err = LoadFile()
	if err != nil || c.AccessToken != "lyngbak_live_OLD" || c.IssuedByLogin {
		t.Errorf("old file = %+v %v, want a pasted token", c, err)
	}
}

func TestLoadFileIgnoresTheEnvToken(t *testing.T) {
	withTempHome(t)
	if err := Save(&Credentials{AccessToken: "lyngbak_live_FILE"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvToken, "lyngbak_live_ENV")
	c, err := LoadFile()
	if err != nil || c.AccessToken != "lyngbak_live_FILE" || c.FromEnv {
		t.Errorf("LoadFile = %+v %v, want the stored token", c, err)
	}
}
