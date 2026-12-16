// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

func TestReadInput(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "secret")
	if err := os.WriteFile(file, []byte("  from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(dir, "big")
	if err := os.WriteFile(big, []byte(strings.Repeat("x", maxInputSize+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, flag, path, stdin string
		terminal                bool
		want, wantErr           string
	}{
		{name: "file", flag: "--key-file", path: file, want: "from-file"},
		{name: "stdin pipe", flag: "--key-file", path: "-", stdin: "piped\n", want: "piped"},
		{name: "stdin terminal", flag: "--key-file", path: "-", stdin: "typed\n", terminal: true, wantErr: "--key-file - reads a pipe, not a terminal"},
		{name: "stdin flag on a terminal", flag: "--token-stdin", path: "-", stdin: "typed\n", terminal: true, wantErr: "--token-stdin reads a pipe, not a terminal"},
		{name: "empty path", flag: "--key-file", path: " ", wantErr: "--key-file cannot be empty"},
		{name: "missing file", flag: "--key-file", path: filepath.Join(dir, "nope"), wantErr: "read --key-file"},
		{name: "too large", flag: "--key-file", path: big, wantErr: "larger than 64 KiB"},
		{name: "blank", flag: "--key-file", path: "-", stdin: " \n", wantErr: "--key-file stdin is empty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readInput(tc.flag, tc.path, strings.NewReader(tc.stdin), func(io.Reader) bool { return tc.terminal })
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || exitCodeOf(err) != exit.CodeUsage {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				if strings.Contains(err.Error(), "typed") {
					t.Errorf("value in error: %v", err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestOneTimeSecretFile(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "existing")
	if err := os.WriteFile(existing, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkNewSecretFile("--out", existing, "secret"); err == nil || !strings.Contains(err.Error(), "already exists; the secret is written only to a new file") {
		t.Errorf("existing: %v", err)
	}
	if err := checkNewSecretFile("--out", "", "secret"); err == nil || exitCodeOf(err) != exit.CodeUsage {
		t.Errorf("empty: %v", err)
	}

	written := filepath.Join(dir, "written")
	f, err := createSecretFile("--out", written)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.write("s3cret\n"); err != nil {
		t.Fatal(err)
	}
	f.discard()
	data, err := os.ReadFile(written)
	if err != nil || string(data) != "s3cret\n" {
		t.Fatalf("written = %q, %v", data, err)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(written); fi.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v", fi.Mode().Perm())
		}
	}
	if _, err := createSecretFile("--out", written); err == nil {
		t.Error("an existing file was opened again")
	}

	dropped := filepath.Join(dir, "dropped")
	f, err = createSecretFile("--out", dropped)
	if err != nil {
		t.Fatal(err)
	}
	f.discard()
	if _, err := os.Stat(dropped); !os.IsNotExist(err) {
		t.Errorf("discarded file left behind: %v", err)
	}
}
