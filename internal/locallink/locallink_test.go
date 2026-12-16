// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package locallink

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const (
	appID = "019a0000-0000-7000-8000-000000000001"
	wsID  = "019a0000-0000-7000-8000-00000000000a"
)

func repo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWriteThenFind(t *testing.T) {
	root := repo(t)
	want := Link{App: "my-app", AppID: appID, Workspace: "Acme", WorkspaceID: wsID}
	path, err := Write(root, want)
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if path != filepath.Join(root, FileName) {
		t.Errorf("path = %s", path)
	}
	data, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(data), "# Written by `lyngbak link`") {
		t.Errorf("file lacks the header:\n%s", data)
	}
	if !Equal(path, want) {
		t.Errorf("Equal = false right after Write")
	}

	sub := filepath.Join(root, "src", "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{root, sub} {
		gotPath, got, err := Find(dir)
		if err != nil {
			t.Fatalf("Find(%s): %v", dir, err)
		}
		if gotPath != path || got == nil || *got != want {
			t.Errorf("Find(%s) = %s %+v, want %s %+v", dir, gotPath, got, path, want)
		}
	}
}

func TestFindStopsAtTheRepoRoot(t *testing.T) {
	outer := t.TempDir()
	writeFile(t, filepath.Join(outer, FileName), "app_id: "+appID+"\nworkspace_id: "+wsID+"\n")
	root := filepath.Join(outer, "repo")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	path, l, err := Find(root)
	if err != nil || l != nil || path != "" {
		t.Errorf("Find = %q %+v %v, want nothing (file above the repo root)", path, l, err)
	}
}

func TestFindWithoutAFile(t *testing.T) {
	path, l, err := Find(repo(t))
	if err != nil || l != nil || path != "" {
		t.Errorf("Find = %q %+v %v, want nothing", path, l, err)
	}
}

func TestFindRejectsABrokenFile(t *testing.T) {
	cases := map[string]string{
		"not yaml":          "app_id: [\n",
		"no app_id":         "workspace_id: " + wsID + "\n",
		"no workspace_id":   "app_id: " + appID + "\n",
		"workspace not id":  "app_id: " + appID + "\nworkspace_id: Acme\n",
		"app_id not a uuid": "app_id: my-app\nworkspace_id: " + wsID + "\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			root := repo(t)
			writeFile(t, filepath.Join(root, FileName), body)
			_, _, err := Find(root)
			var ee *exit.Error
			if !errors.As(err, &ee) || ee.Code != exit.CodeUsage {
				t.Fatalf("err = %v, want a usage error", err)
			}
			if !strings.Contains(err.Error(), FileName) || !strings.Contains(err.Error(), "lyngbak link") {
				t.Errorf("err = %v, want the path and the fix", err)
			}
		})
	}
}

func TestFindNormalizesTheWorkspaceID(t *testing.T) {
	root := repo(t)
	writeFile(t, filepath.Join(root, FileName), "app_id: "+appID+"\nworkspace_id: "+strings.ToUpper(wsID)+"\n")
	_, l, err := Find(root)
	if err != nil || l == nil || l.WorkspaceID != wsID {
		t.Errorf("Find = %+v %v, want workspace_id lower-cased", l, err)
	}
}

const validBody = "app_id: " + appID + "\nworkspace_id: " + wsID + "\n"

func TestFindOutsideARepositoryFindsNothing(t *testing.T) {
	dir := t.TempDir() // no .git anywhere up to /, assuming the temp dir isn't inside a repo
	writeFile(t, filepath.Join(dir, FileName), validBody)
	sub := filepath.Join(dir, "work")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	path, l, err := Find(sub)
	if err != nil || l != nil || path != "" {
		t.Errorf("Find = %q %+v %v, want no link outside a repository", path, l, err)
	}
}

func TestFindHonoursAWorktreeGitFile(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".git"), "gitdir: /elsewhere/.git/worktrees/x\n")
	writeFile(t, filepath.Join(root, FileName), validBody)
	_, l, err := Find(root)
	if err != nil || l == nil || l.AppID != appID {
		t.Errorf("Find = %+v %v, want the link in a worktree", l, err)
	}
}

func TestFindRefusesNonRegularAndOversizedFiles(t *testing.T) {
	t.Run("symlink", func(t *testing.T) {
		root := repo(t)
		target := filepath.Join(t.TempDir(), "elsewhere.yaml")
		writeFile(t, target, validBody)
		if err := os.Symlink(target, filepath.Join(root, FileName)); err != nil {
			t.Skip("symlinks unavailable:", err)
		}
		assertBroken(t, root, "not a regular file")
	})
	t.Run("directory", func(t *testing.T) {
		root := repo(t)
		if err := os.Mkdir(filepath.Join(root, FileName), 0o755); err != nil {
			t.Fatal(err)
		}
		assertBroken(t, root, "not a regular file")
	})
	t.Run("oversized", func(t *testing.T) {
		root := repo(t)
		writeFile(t, filepath.Join(root, FileName), validBody+"# "+strings.Repeat("x", maxSize)+"\n")
		assertBroken(t, root, "larger than 64 KiB")
	})
}

func assertBroken(t *testing.T, root, reason string) {
	t.Helper()
	_, _, err := Find(root)
	var be *BrokenError
	var ee *exit.Error
	if !errors.As(err, &be) || !errors.As(err, &ee) || ee.Code != exit.CodeUsage {
		t.Fatalf("err = %v, want a BrokenError with a usage exit code", err)
	}
	if be.Reason != reason {
		t.Errorf("reason = %q, want %q", be.Reason, reason)
	}
}
