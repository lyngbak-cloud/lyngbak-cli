// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
)

// tarContents maps each entry of a .tar.gz to its content and mode.
func tarContents(t *testing.T, r io.Reader) map[string]string {
	t.Helper()
	gz, err := gzip.NewReader(r)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(tr)
		out[h.Name] = string(data) + " " + os.FileMode(h.Mode).Perm().String()
	}
}

func packed(t *testing.T, git *fakeGit, dir string) (map[string]string, string) {
	t.Helper()
	var errOut bytes.Buffer
	a, err := packSource(context.Background(), git, dir, &errOut)
	if err != nil {
		t.Fatalf("packSource: %v", err)
	}
	defer a.remove()
	return tarContents(t, a.file), errOut.String()
}

func TestPackSourceTakesWhatGitWouldCommit(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"app.js": "1", "node_modules/x/index.js": "dep", "bin/start": "#!/bin/sh"})
	if err := os.Chmod(filepath.Join(dir, "bin/start"), 0o755); err != nil {
		t.Fatal(err)
	}
	git := newFakeGit()
	git.files = []localgit.File{{Path: "bin/start"}, {Path: "app.js"}, {Path: "deleted.js"}}

	got, msg := packed(t, git, dir)

	want := map[string]string{"app.js": "1 -rw-r--r--", "bin/start": "#!/bin/sh -rwxr-xr-x"}
	if len(got) != len(want) || got["app.js"] != want["app.js"] || got["bin/start"] != want["bin/start"] {
		t.Errorf("packed %v, want %v", got, want)
	}
	if !strings.Contains(msg, ".gitignore respected") || !strings.Contains(msg, "Left out 1 entry") {
		t.Errorf("message = %q", msg)
	}
}

func TestPackSourceOutsideGitLeavesOutGitAndEnvFilesAndLinks(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"main.go": "package main", ".env": "SECRET=1", ".env.local": "x", "lib/.git/HEAD": "ref", ".node-version": "22"})
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "passwd")); err != nil {
		t.Fatal(err)
	}

	got, _ := packed(t, &fakeGit{}, dir)

	if len(got) != 2 || got["main.go"] == "" || got[".node-version"] == "" {
		t.Errorf("packed %v, want main.go and .node-version only", got)
	}
}

func TestDeployUploadRefusesAnOversizedFolderBeforeUploading(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(appServer(t, registeredKeyJSON, nil))
	defer srv.Close()
	old := maxSourceArchive
	maxSourceArchive = 512
	t.Cleanup(func() { maxSourceArchive = old })
	dir := t.TempDir()
	random := make([]byte, 8192)
	_, _ = rand.Read(random)
	writeTree(t, dir, map[string]string{"blob": string(random)})

	r := runDeployCmd(t, []string{"my-app", "--upload", "--dir", dir}, srv.URL, &fakeGit{remotes: map[string]string{}}, registeredKeySrc(), "")

	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "upload limit") {
		t.Fatalf("exit %d, err %v", r.exitCode, r.err)
	}
}

func TestDeployUploadSendsTheFolderWithoutGit(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	apps := appServer(t, registeredKeyJSON, nil)
	var uploaded map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apps/"+linkAppID+"/deploy/source" {
			apps(w, r)
			return
		}
		_, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		p, err := multipart.NewReader(r.Body, params["boundary"]).NextPart()
		if err != nil {
			t.Errorf("NextPart: %v", err)
			return
		}
		uploaded = tarContents(t, p)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"uuid":"d-1","state":"pending"}`))
	}))
	defer srv.Close()
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"index.js": "console.log(1)"})
	git := &fakeGit{remotes: map[string]string{}}

	r := runDeployCmd(t, []string{"my-app", "--upload", "--dir", dir}, srv.URL, git, registeredKeySrc(), "")

	if r.err != nil {
		t.Fatalf("deploy --upload: %v\n%s", r.err, r.stderr)
	}
	if uploaded["index.js"] != "console.log(1) -rw-r--r--" {
		t.Errorf("uploaded %v", uploaded)
	}
	if !strings.Contains(r.stdout, "Deployment d-1 started") || !strings.Contains(r.stderr, "lyngbak deployments logs d-1 my-app --follow") {
		t.Errorf("stdout %q stderr %q", r.stdout, r.stderr)
	}
	if len(git.pushed) != 0 || len(git.setCalls) != 0 {
		t.Errorf("touched git: pushed %v remotes %v", git.pushed, git.setCalls)
	}
}

func TestDeployDirNeedsUpload(t *testing.T) {
	r := runDeployCmd(t, []string{"my-app", "--dir", "x"}, "http://unused", newFakeGit(), registeredKeySrc(), "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "--upload") {
		t.Fatalf("exit %d, err %v", r.exitCode, r.err)
	}
}

func TestPackSourceWithoutGitOnThePathWalksTheFolder(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"main.py": "print(1)"})

	var errOut bytes.Buffer
	git := optionalGit{localgit.New()}
	if url, err := git.RemoteURL(context.Background(), "lyngbak"); url != "" || err != nil {
		t.Fatalf("RemoteURL = %q, %v", url, err)
	}
	a, err := packSource(context.Background(), git, dir, &errOut)
	if err != nil {
		t.Fatalf("packSource: %v", err)
	}
	defer a.remove()
	if got := tarContents(t, a.file); len(got) != 1 || got["main.py"] == "" {
		t.Errorf("packed %v", got)
	}
}

func TestPackSourceTakesTheExecutableBitFromGitOrAShebang(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"tool": "binary", "run.sh": "#!/bin/sh", "a.txt": "#"})
	git := newFakeGit()
	git.files = []localgit.File{{Path: "tool", Executable: true}, {Path: "run.sh"}, {Path: "a.txt"}}

	got, _ := packed(t, git, dir)

	want := map[string]string{"tool": "binary -rwxr-xr-x", "run.sh": "#!/bin/sh -rwxr-xr-x", "a.txt": "# -rw-r--r--"}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s packed as %q, want %q", name, got[name], w)
		}
	}
}

func TestPackSourceRefusesARepositoryGitCannotList(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{".git/HEAD": "broken", ".gitignore": "master.key", "app/master.key": "secret"})

	for _, sub := range []string{dir, filepath.Join(dir, "app")} {
		_, err := packSource(context.Background(), optionalGit{localgit.New()}, sub, io.Discard)
		if err == nil || !strings.Contains(err.Error(), ".gitignore cannot be respected") {
			t.Errorf("packSource(%s) = %v, want a refusal", sub, err)
		}
	}
}
