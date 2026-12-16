// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/ui"
)

// maxStaticArchive is the upload limit; a var so tests can lower it.
var maxStaticArchive = api.MaxStaticArchiveSize

var errArchiveTooLarge = errors.New("archive too large")

// siteArchive is a packed site in a temporary file, positioned at its start.
type siteArchive struct {
	file *os.File
	size int64
}

func (a *siteArchive) remove() {
	name := a.file.Name()
	_ = a.file.Close()
	_ = os.Remove(name)
}

// capWriter fails once more than max bytes would be written, so an
// oversized folder is never written out in full.
type capWriter struct {
	w   io.Writer
	n   int64
	max int64
}

func (c *capWriter) Write(p []byte) (int, error) {
	if c.n+int64(len(p)) > c.max {
		return 0, errArchiveTooLarge
	}
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// packSite zips the regular files under dir, paths relative to dir, into a
// temporary file. Names starting with a dot (.env, .npmrc, .git) are left
// out except .well-known, as are symlinks and special files. It fails before
// any upload when the folder has no files or the zip would exceed
// maxStaticArchive.
func packSite(dir string, errOut io.Writer) (*siteArchive, error) {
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
	tmp, err := os.CreateTemp("", "lyngbak-static-*.zip")
	if err != nil {
		return nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("create archive: %w", err))
	}
	archive := &siteArchive{file: tmp}
	tmpInfo, err := tmp.Stat()
	if err != nil {
		archive.remove()
		return nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("create archive: %w", err))
	}
	cw := &capWriter{w: tmp, max: maxStaticArchive}
	zw := zip.NewWriter(cw)
	files, skipped, hasIndex := 0, 0, false
	var hidden []string
	walkErr := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != root && isHiddenName(d.Name()) {
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				hidden = append(hidden, rel+"/")
				return filepath.SkipDir
			}
			hidden = append(hidden, rel)
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			skipped++
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if os.SameFile(info, tmpInfo) {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		if name == "index.html" {
			hasIndex = true
		}
		h, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		h.Name = name
		h.Method = zip.Deflate
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		_, err = io.Copy(w, f)
		f.Close()
		if err != nil {
			return err
		}
		files++
		return nil
	})
	if walkErr == nil {
		walkErr = zw.Close()
	}
	if walkErr != nil {
		archive.remove()
		if errors.Is(walkErr, errArchiveTooLarge) {
			return nil, exit.New(exit.CodeUsage, fmt.Sprintf("%s packs to more than the %s upload limit; deploy a smaller folder", dir, humanBytes(maxStaticArchive)))
		}
		return nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("pack %s: %w", dir, walkErr))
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
	fmt.Fprintf(errOut, "Packed %s from %s (%s).\n", count(files, "file", "files"), dir, humanBytes(archive.size))
	if len(hidden) > 0 {
		fmt.Fprintf(errOut, "Left out %s starting with a dot: %s.\n", count(len(hidden), "name", "names"), shortList(hidden, 5))
	}
	if skipped > 0 {
		fmt.Fprintf(errOut, "Left out %s (symlinks or special files).\n", count(skipped, "entry", "entries"))
	}
	if !hasIndex {
		fmt.Fprintf(errOut, "%s %s has no index.html at its top level, so the site root has no page.\n", ui.Yellow(errOut, "Note:"), dir)
	}
	return archive, nil
}

func isHiddenName(name string) bool {
	return strings.HasPrefix(name, ".") && name != ".well-known"
}

func shortList(names []string, max int) string {
	if len(names) <= max {
		return strings.Join(names, ", ")
	}
	return strings.Join(names[:max], ", ") + fmt.Sprintf(" and %d more", len(names)-max)
}
