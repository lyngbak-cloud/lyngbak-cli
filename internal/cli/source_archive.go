// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package cli

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/localgit"
)

// maxSourceArchive is the upload limit; a var so tests can lower it.
var maxSourceArchive = api.MaxSourceArchiveSize

// packSource writes the app's source under dir as a .tar.gz in a temporary
// file. Inside a git work tree it takes the files git would commit, so
// .gitignore keeps dependencies, build output and secrets out, and uncommitted
// changes go in. Elsewhere it takes every file but .git and .env files.
// Symlinks and special files are left out, since the server refuses them.
func packSource(ctx context.Context, git localgit.Git, dir string, errOut io.Writer) (*siteArchive, error) {
	fi, err := os.Stat(dir)
	if err != nil {
		return nil, exit.Wrap(exit.CodeUsage, fmt.Errorf("cannot read --dir %s: %w", dir, err))
	}
	if !fi.IsDir() {
		return nil, exit.New(exit.CodeUsage, fmt.Sprintf("%s is not a directory", dir))
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, exit.Wrap(exit.CodeUsage, fmt.Errorf("cannot read --dir %s: %w", dir, err))
	}
	names, fromGit, err := sourceFiles(ctx, git, root)
	if err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp("", "lyngbak-source-*.tar.gz")
	if err != nil {
		return nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("create archive: %w", err))
	}
	archive := &siteArchive{file: tmp}
	cw := &capWriter{w: tmp, max: maxSourceArchive}
	gz := gzip.NewWriter(cw)
	tw := tar.NewWriter(gz)
	files, skipped := 0, 0
	for _, f := range names {
		added, err := addSourceFile(tw, root, f)
		if err != nil {
			archive.remove()
			if errors.Is(err, errArchiveTooLarge) {
				return nil, tooLarge(dir, fromGit)
			}
			return nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("pack %s: %w", dir, err))
		}
		if added {
			files++
		} else {
			skipped++
		}
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		archive.remove()
		if errors.Is(err, errArchiveTooLarge) {
			return nil, tooLarge(dir, fromGit)
		}
		return nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("pack %s: %w", dir, err))
	}
	if files == 0 {
		archive.remove()
		return nil, exit.New(exit.CodeUsage, fmt.Sprintf("no files to deploy in %s", dir))
	}
	archive.size = cw.n
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		archive.remove()
		return nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("read archive: %w", err))
	}
	source := "every file but .git and .env files"
	if fromGit {
		source = "the files git tracks or would add (.gitignore respected)"
	}
	fmt.Fprintf(errOut, "Packed %s from %s, %s (%s).\n", count(files, "file", "files"), dir, source, humanBytes(archive.size))
	if skipped > 0 {
		fmt.Fprintf(errOut, "Left out %s (symlinks, special files or files git lists that are gone).\n", count(skipped, "entry", "entries"))
	}
	return archive, nil
}

func tooLarge(dir string, fromGit bool) error {
	hint := "leave dependencies and build output out of the folder"
	if fromGit {
		hint = "add dependencies and build output to .gitignore"
	}
	return exit.New(exit.CodeUsage, fmt.Sprintf("%s packs to more than the %s upload limit; %s", dir, humanBytes(maxSourceArchive), hint))
}

// sourceFiles lists the files to pack, slash-separated and relative to root.
func sourceFiles(ctx context.Context, git localgit.Git, root string) ([]localgit.File, bool, error) {
	names, ok, err := git.ListFiles(ctx, root)
	if err != nil {
		return nil, false, err
	}
	if ok {
		sort.Slice(names, func(i, j int) bool { return names[i].Path < names[j].Path })
		return names, true, nil
	}
	if repo, found := enclosingRepo(root); found {
		return nil, false, exit.New(exit.CodeGeneral, fmt.Sprintf("%s is in the git repository %s, but git could not list its files, so .gitignore cannot be respected; "+
			"check that git is installed and `git status` works there, or upload a folder outside the repository", root, repo))
	}
	names = nil
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == ".env" || strings.HasPrefix(d.Name(), ".env.") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		names = append(names, localgit.File{Path: filepath.ToSlash(rel)})
		return nil
	})
	if err != nil {
		return nil, false, exit.Wrap(exit.CodeGeneral, fmt.Errorf("read %s: %w", root, err))
	}
	return names, false, nil
}

func enclosingRepo(dir string) (string, bool) {
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

// addSourceFile writes file to tw when it is a regular file inside root, and
// reports false for anything else. Modes are 0755 or 0644, as git keeps them;
// Windows has no executable bit, so git's own record and a #! line count too.
func addSourceFile(tw *tar.Writer, root string, file localgit.File) (bool, error) {
	path := filepath.Join(root, filepath.FromSlash(file.Path))
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	content := bufio.NewReader(f)
	start, _ := content.Peek(2)
	h, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return false, err
	}
	h.Name = file.Path
	h.Uid, h.Gid, h.Uname, h.Gname = 0, 0, "", ""
	h.Mode = 0o644
	if file.Executable || info.Mode()&0o111 != 0 || string(start) == "#!" {
		h.Mode = 0o755
	}
	if err := tw.WriteHeader(h); err != nil {
		return false, err
	}
	_, err = io.CopyN(tw, content, info.Size())
	return true, err
}
