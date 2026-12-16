// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package sshkeys

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParse(t *testing.T) {
	cases := []struct {
		in                        string
		wantType, wantBody, wantC string
	}{
		{"ssh-ed25519 AAAAC3Nza user@host", "ssh-ed25519", "AAAAC3Nza", "user@host"},
		{"ssh-rsa AAAAB3Nza", "ssh-rsa", "AAAAB3Nza", ""},
		{"  ssh-ed25519   AAAA   a comment here  ", "ssh-ed25519", "AAAA", "a comment here"},
		{"garbage", "garbage", "", ""},
	}
	for _, c := range cases {
		k := Parse(c.in, "/x.pub")
		if k.Type != c.wantType || k.Body != c.wantBody || k.Comment != c.wantC {
			t.Errorf("Parse(%q) = {%q,%q,%q}; want {%q,%q,%q}", c.in, k.Type, k.Body, k.Comment, c.wantType, c.wantBody, c.wantC)
		}
	}
}

func TestSameKeyIgnoresComment(t *testing.T) {
	a := Parse("ssh-ed25519 AAAAC3body laptop@home", "")
	b := Parse("ssh-ed25519 AAAAC3body ci@runner", "") // same key, different comment
	if !SameKey(a, b) {
		t.Error("SameKey should be true when only the comment differs")
	}
	c := Parse("ssh-ed25519 DIFFERENTbody laptop@home", "")
	if SameKey(a, c) {
		t.Error("SameKey should be false when the body differs")
	}
	d := Parse("ssh-rsa AAAAC3body laptop@home", "") // same body, different type
	if SameKey(a, d) {
		t.Error("SameKey should be false when the type differs")
	}
	empty := Parse("garbage", "")
	if SameKey(empty, empty) {
		t.Error("SameKey should be false for a key with an empty body")
	}
}

func TestDiscoverOrdersAndFilters(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("custom.pub", "ssh-ed25519 AAAAcustom me@x")
	write("id_rsa.pub", "ssh-rsa AAAArsa me@x")
	write("id_ed25519.pub", "ssh-ed25519 AAAAed me@x")
	write("id_rsa", "PRIVATE KEY; must be ignored")                        // no .pub suffix
	write("empty.pub", "   ")                                              // invalid, skipped
	if err := os.Mkdir(filepath.Join(dir, "sub.pub"), 0o755); err != nil { // dir, skipped
		t.Fatal(err)
	}

	keys, err := New().Discover(dir)
	if err != nil {
		t.Fatalf("Discover: %v", err)
	}
	if len(keys) != 3 {
		t.Fatalf("found %d keys, want 3: %+v", len(keys), keys)
	}
	wantOrder := []string{"id_ed25519.pub", "id_rsa.pub", "custom.pub"}
	for i, w := range wantOrder {
		if filepath.Base(keys[i].Path) != w {
			t.Errorf("keys[%d] = %s, want %s", i, filepath.Base(keys[i].Path), w)
		}
	}
}

func TestDiscoverMissingDir(t *testing.T) {
	keys, err := New().Discover(filepath.Join(t.TempDir(), "does-not-exist"))
	if err != nil {
		t.Fatalf("Discover(missing) error = %v; want nil", err)
	}
	if len(keys) != 0 {
		t.Errorf("want 0 keys, got %d", len(keys))
	}
}
