// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package localgit

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// newRepo creates a temp git repo with one commit and returns a realGit
// rooted there. Skips the test if git is unavailable.
func newRepo(t *testing.T) *realGit {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	g := &realGit{dir: dir}
	ctx := context.Background()
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.email", "t@example.com"},
		{"config", "user.name", "Test"},
		{"checkout", "-q", "-b", "main"},
	} {
		if _, _, err := g.run(ctx, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := g.run(ctx, "add", "."); err != nil {
		t.Fatal(err)
	}
	if _, _, err := g.run(ctx, "commit", "-q", "-m", "init"); err != nil {
		t.Fatal(err)
	}
	return g
}

func TestRealGitRepoStateAndRemotes(t *testing.T) {
	g := newRepo(t)
	ctx := context.Background()

	if ok, err := g.IsRepo(ctx); err != nil || !ok {
		t.Fatalf("IsRepo = %v, %v; want true", ok, err)
	}
	if ok, err := g.HasCommits(ctx); err != nil || !ok {
		t.Fatalf("HasCommits = %v, %v; want true", ok, err)
	}
	if br, err := g.CurrentBranch(ctx); err != nil || br != "main" {
		t.Fatalf("CurrentBranch = %q, %v; want main", br, err)
	}
	if dirty, err := g.IsDirty(ctx); err != nil || dirty {
		t.Fatalf("IsDirty = %v, %v; want false on clean tree", dirty, err)
	}

	if err := os.WriteFile(filepath.Join(g.dir, "new.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if dirty, err := g.IsDirty(ctx); err != nil || !dirty {
		t.Fatalf("IsDirty after write = %v, %v; want true", dirty, err)
	}

	if dirty, err := g.IsDirty(ctx, "new.txt"); err != nil || dirty {
		t.Fatalf("IsDirty ignoring new.txt = %v, %v; want false", dirty, err)
	}
	if err := os.WriteFile(filepath.Join(g.dir, "f.txt"), []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if dirty, err := g.IsDirty(ctx, "new.txt", "f.txt"); err != nil || !dirty {
		t.Fatalf("IsDirty with a tracked change = %v, %v; want true (only untracked paths are ignored)", dirty, err)
	}

	if u, err := g.RemoteURL(ctx, "miget"); err != nil || u != "" {
		t.Fatalf("RemoteURL(absent) = %q, %v; want \"\"", u, err)
	}
	const url1 = "git@ssh.eu-east-1.migetapp.com:cmpeqe/app.git"
	if err := g.SetRemoteURL(ctx, "miget", url1); err != nil {
		t.Fatalf("SetRemoteURL add: %v", err)
	}
	if u, err := g.RemoteURL(ctx, "miget"); err != nil || u != url1 {
		t.Fatalf("RemoteURL after add = %q, %v; want %q", u, err, url1)
	}
	const url2 = "git@ssh.us-east-1.migetapp.com:migetx/app.git"
	if err := g.SetRemoteURL(ctx, "miget", url2); err != nil {
		t.Fatalf("SetRemoteURL update: %v", err)
	}
	if u, _ := g.RemoteURL(ctx, "miget"); u != url2 {
		t.Fatalf("RemoteURL after update = %q; want %q", u, url2)
	}
}

func TestRealGitPushToBareRemote(t *testing.T) {
	g := newRepo(t)
	ctx := context.Background()

	bare := t.TempDir()
	if err := exec.Command("git", "init", "-q", "--bare", bare).Run(); err != nil {
		t.Fatalf("init bare: %v", err)
	}
	if err := g.SetRemoteURL(ctx, "miget", bare); err != nil {
		t.Fatalf("SetRemoteURL: %v", err)
	}

	var out, errBuf bytes.Buffer
	if err := g.Push(ctx, "miget", "main", &out, &errBuf); err != nil {
		t.Fatalf("Push: %v (stderr: %s)", err, errBuf.String())
	}
	check := exec.Command("git", "--git-dir", bare, "rev-parse", "--verify", "main")
	if err := check.Run(); err != nil {
		t.Errorf("pushed branch not found in bare repo: %v", err)
	}
}

func TestRealGitIsRepoFalseOutsideRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	g := &realGit{dir: t.TempDir()}
	if ok, err := g.IsRepo(context.Background()); err != nil || ok {
		t.Fatalf("IsRepo(non-repo) = %v, %v; want false, nil", ok, err)
	}
}

func TestRealGitTopLevelFromASubdirectory(t *testing.T) {
	g := newRepo(t)
	sub := filepath.Join(g.dir, "src", "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	got, err := (&realGit{dir: sub}).TopLevel(context.Background())
	if err != nil {
		t.Fatalf("TopLevel: %v", err)
	}
	want, _ := filepath.EvalSymlinks(g.dir)
	if gotReal, _ := filepath.EvalSymlinks(got); gotReal != want {
		t.Errorf("TopLevel = %s, want %s", got, want)
	}
}

func TestRealGitInit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	g := &realGit{dir: t.TempDir()}
	ctx := context.Background()
	if ok, _ := g.IsRepo(ctx); ok {
		t.Fatal("temp dir is already a repository")
	}
	if err := g.Init(ctx); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if ok, err := g.IsRepo(ctx); err != nil || !ok {
		t.Fatalf("IsRepo after Init = %v, %v; want true", ok, err)
	}
	if ok, err := g.HasCommits(ctx); err != nil || ok {
		t.Fatalf("HasCommits after Init = %v, %v; want false", ok, err)
	}
}

func TestRealGitListFilesRespectsGitignoreAndTakesUntracked(t *testing.T) {
	g := newRepo(t)
	for name, content := range map[string]string{".gitignore": "node_modules/\n", "node_modules/x.js": "dep", "sub/new.js": "1"} {
		p := filepath.Join(g.dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	files, ok, err := g.ListFiles(context.Background(), g.dir)
	if err != nil || !ok {
		t.Fatalf("ListFiles = %v, %v", ok, err)
	}
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	if want := []File{{Path: ".gitignore"}, {Path: "f.txt"}, {Path: "sub/new.js"}}; !slices.Equal(files, want) {
		t.Errorf("files = %v, want %v", files, want)
	}
	if sub, _, _ := g.ListFiles(context.Background(), filepath.Join(g.dir, "sub")); !slices.Equal(sub, []File{{Path: "new.js"}}) {
		t.Errorf("files under sub = %v, want [new.js]", sub)
	}
	if _, ok, err := g.ListFiles(context.Background(), t.TempDir()); ok || err != nil {
		t.Errorf("outside a repository: ok %v, err %v", ok, err)
	}
}

func TestRealGitListFilesReportsTheRecordedExecutableBit(t *testing.T) {
	g := newRepo(t)
	if _, nonZero, err := g.run(context.Background(), "update-index", "--chmod=+x", "f.txt"); err != nil || nonZero {
		t.Fatalf("update-index: %v, %v", nonZero, err)
	}

	files, ok, err := g.ListFiles(context.Background(), g.dir)

	if want := []File{{Path: "f.txt", Executable: true}}; err != nil || !ok || !slices.Equal(files, want) {
		t.Errorf("ListFiles = %v, %v, %v; want %v", files, ok, err, want)
	}
}
