// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

// Object deletes and renames act on at most this many keys per request
// (the server lists them without paging).
const serverBatchLimit = 1000

// maxWalkEntries bounds a recursive listing.
const maxWalkEntries = 100000

// A transfer from transferProgressMin bytes reports progress every
// transferProgressEvery.
var (
	transferProgressMin   int64 = 8 << 20
	transferProgressEvery       = 2 * time.Second
)

func (d bucketsDeps) addObjectCmds(cmd *cobra.Command) {
	cmd.AddCommand(d.newCpCmd(), d.newMvCmd(), d.newRmCmd(), d.newMkdirCmd())
}

// parseObjectRef splits BUCKET/KEY; the key may be empty.
func parseObjectRef(ref string) (bucket, key string, err error) {
	bucket, key, _ = strings.Cut(ref, "/")
	if strings.TrimSpace(bucket) == "" {
		return "", "", exit.New(exit.CodeUsage, fmt.Sprintf("invalid object path %q; expected BUCKET/KEY", ref))
	}
	return bucket, key, nil
}

// objectTarget is a bucket with a client bound to its workspace.
type objectTarget struct {
	ctx    context.Context
	client *api.Client
	bucket api.Bucket
}

func (d bucketsDeps) objectTarget(cmd *cobra.Command, bucketIdent string) (*objectTarget, error) {
	ctx, client, b, err := d.target(cmd, bucketIdent)
	if err != nil {
		return nil, err
	}
	return &objectTarget{ctx: ctx, client: client, bucket: b}, nil
}

// withCode prefixes err's message and keeps its exit code.
func withCode(err error, format string, args ...any) error {
	return exit.Wrap(exitCodeOf(err), fmt.Errorf(format+": %w", append(args, err)...))
}

func (d bucketsDeps) listObjects(cmd *cobra.Command, ref string, limit int, all bool) error {
	if limit < 1 || limit > serverBatchLimit {
		return exit.New(exit.CodeUsage, fmt.Sprintf("--limit must be between 1 and %d", serverBatchLimit))
	}
	ident, prefix, err := parseObjectRef(ref)
	if err != nil {
		return err
	}
	t, err := d.objectTarget(cmd, ident)
	if err != nil {
		return err
	}
	var objects []api.BucketObject
	more, cursor := false, ""
	for {
		page, err := t.client.ListObjects(t.ctx, t.bucket.UUID, api.ListObjectsOptions{Prefix: prefix, Limit: limit, Cursor: cursor})
		if err != nil {
			return err
		}
		objects = append(objects, page.Objects...)
		more = page.HasMore && page.NextCursor != ""
		if !all || !more {
			break
		}
		cursor = page.NextCursor
	}
	if jsonOutput(cmd) {
		if err := printJSON(cmd, objects); err != nil {
			return err
		}
	} else if err := printObjects(cmd, t.bucket.Name, prefix, objects); err != nil {
		return err
	}
	if more && !all && len(objects) > 0 {
		fmt.Fprintf(cmd.ErrOrStderr(), "More objects follow; list them all with: lyngbak buckets ls %s --all\n", ref)
	}
	return nil
}

func printObjects(cmd *cobra.Command, bucket, prefix string, objects []api.BucketObject) error {
	out := cmd.OutOrStdout()
	if len(objects) == 0 {
		where := ""
		if prefix != "" {
			where = fmt.Sprintf(" under %q", prefix)
		}
		fmt.Fprintf(out, "No objects in bucket %s%s; upload one with: lyngbak buckets cp FILE %s/KEY\n", bucket, where, bucket)
		return nil
	}
	tbl := output.NewTable([]string{"key", "size", "modified"})
	for _, o := range objects {
		tbl.Row(o.Key, humanBytes(o.Size), dash(o.LastModified))
	}
	return tbl.Render(out)
}

// walk lists every file and folder whose key starts with prefix, following
// pages and descending into folders (the API lists one level at a time).
func walk(ctx context.Context, client *api.Client, uuid, prefix string) ([]api.BucketObject, error) {
	var out []api.BucketObject
	queue := []string{prefix}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		cursor := ""
		for {
			page, err := client.ListObjects(ctx, uuid, api.ListObjectsOptions{Prefix: p, Limit: serverBatchLimit, Cursor: cursor})
			if err != nil {
				return nil, err
			}
			for _, o := range page.Objects {
				if !strings.HasPrefix(o.Key, prefix) || o.Key == p {
					continue
				}
				out = append(out, o)
				if o.IsFolder {
					queue = append(queue, o.Key)
				}
			}
			if len(out) > maxWalkEntries {
				return nil, exit.New(exit.CodeUsage, fmt.Sprintf("more than %d objects start with %q; narrow the prefix", maxWalkEntries, prefix))
			}
			if !page.HasMore || page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

// objectExists reports an object with exactly key (a folder when key ends
// in "/"). A listing never returns
// the object whose key equals its prefix, so
// the level is listed from the key less its last character.
func objectExists(ctx context.Context, client *api.Client, uuid, key string) (bool, error) {
	if key == "" {
		return false, nil
	}
	cursor := ""
	for {
		page, err := client.ListObjects(ctx, uuid, api.ListObjectsOptions{Prefix: key[:len(key)-1], Limit: serverBatchLimit, Cursor: cursor})
		if err != nil {
			return false, err
		}
		for _, o := range page.Objects {
			if o.Key == key && o.IsFolder == strings.HasSuffix(key, "/") {
				return true, nil
			}
		}
		if !page.HasMore || page.NextCursor == "" {
			return false, nil
		}
		cursor = page.NextCursor
	}
}

func files(objects []api.BucketObject) []api.BucketObject {
	var fs []api.BucketObject
	for _, o := range objects {
		if !o.IsFolder {
			fs = append(fs, o)
		}
	}
	return fs
}

func totalSize(objects []api.BucketObject) int64 {
	var n int64
	for _, o := range files(objects) {
		n += o.Size
	}
	return n
}

// prefixTarget is what one delete or rename request will touch: the key
// sent to the API and every object under it.
type prefixTarget struct {
	key      string
	folder   bool
	affected []api.BucketObject
}

// resolvePrefix settles what a delete or rename of key touches. The API
// acts on every object whose key starts with the key it is sent, so a file
// whose key prefixes other objects is refused rather than taking them
// along. A folder (key ending in "/", or a name with no such file) is sent
// with its "/" and needs allowFolder; with rawPrefix, key is used as given.
func resolvePrefix(ctx context.Context, client *api.Client, b api.Bucket, key, verb string, allowFolder, rawPrefix bool) (prefixTarget, error) {
	notFound := exit.New(exit.CodeNotFound, fmt.Sprintf("no object %q in bucket %s; list them with: lyngbak buckets ls %s", key, b.Name, b.Name))
	entries, err := walk(ctx, client, b.UUID, key)
	if err != nil {
		return prefixTarget{}, err
	}
	exists, err := objectExists(ctx, client, b.UUID, key)
	if err != nil {
		return prefixTarget{}, err
	}
	folderKey := strings.HasSuffix(key, "/")
	if exists {
		entries = append([]api.BucketObject{{Key: key, IsFolder: folderKey}}, entries...)
	}
	if len(entries) == 0 {
		return prefixTarget{}, notFound
	}
	if rawPrefix {
		return prefixTarget{key: key, folder: true, affected: entries}, nil
	}
	if !exists || folderKey {
		folder := key
		if !strings.HasSuffix(folder, "/") {
			folder += "/"
		}
		var under []api.BucketObject
		isFolder := false
		for _, o := range entries {
			if o.Key == folder {
				isFolder = true
				continue
			}
			if strings.HasPrefix(o.Key, folder) {
				under = append(under, o)
			}
		}
		if !isFolder && len(under) == 0 && !strings.HasSuffix(key, "/") {
			return prefixTarget{}, notFound
		}
		if !allowFolder {
			return prefixTarget{}, exit.New(exit.CodeUsage, fmt.Sprintf("%q is a folder in bucket %s; pass --recursive to %s it and everything in it", strings.TrimSuffix(key, "/"), b.Name, verb))
		}
		return prefixTarget{key: folder, folder: true, affected: under}, nil
	}
	var others []string
	for _, o := range entries {
		if o.Key != key {
			others = append(others, o.Key)
		}
	}
	if len(others) > 0 {
		return prefixTarget{}, exit.New(exit.CodeUsage, fmt.Sprintf("refusing to %s %q: Lyngbak's API would also %s every object whose key starts with it; %s",
			verb, key, verb, sample(others, 5)))
	}
	return prefixTarget{key: key, affected: entries}, nil
}

// sample renders up to n items and how many more there are.
func sample(items []string, n int) string {
	if len(items) <= n {
		return strings.Join(items, ", ")
	}
	return strings.Join(items[:n], ", ") + fmt.Sprintf(" and %d more", len(items)-n)
}

func (d bucketsDeps) newRmCmd() *cobra.Command {
	var recursive, yes bool
	cmd := &cobra.Command{
		Use:   "rm BUCKET/KEY...",
		Short: "Delete objects from a bucket",
		Long: "Delete objects. Lists what will be deleted and asks first; --yes skips the\n" +
			"prompt (required without a terminal).\n\n" +
			"A KEY names one object. --recursive treats it as a prefix and deletes every\n" +
			"object whose key starts with it (end it in \"/\" to stay inside a folder);\n" +
			"the count is shown before asking. Lyngbak's API deletes by prefix, so deleting\n" +
			"a.txt while a.txt.bak exists is refused instead of removing both.\n\n" +
			"To delete the bucket itself: lyngbak buckets delete BUCKET",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.rm(cmd, args, recursive, yes)
		},
	}
	cmd.Flags().BoolVarP(&recursive, "recursive", "r", false, "Delete everything whose key starts with each KEY")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Delete without asking")
	return cmd
}

func (d bucketsDeps) rm(cmd *cobra.Command, refs []string, recursive, yes bool) error {
	var ident string
	var keys []string
	for _, ref := range refs {
		bk, key, err := parseObjectRef(ref)
		if err != nil {
			return err
		}
		if key == "" || key == "/" {
			return exit.New(exit.CodeUsage, fmt.Sprintf("%q names no object; to delete the bucket and everything in it use: lyngbak buckets delete %s", ref, bk))
		}
		if ident != "" && bk != ident {
			return exit.New(exit.CodeUsage, "rm acts on one bucket at a time")
		}
		ident = bk
		keys = append(keys, key)
	}
	t, err := d.objectTarget(cmd, ident)
	if err != nil {
		return err
	}
	var targets []prefixTarget
	var items []string
	nFiles := 0
	for _, key := range keys {
		pt, err := resolvePrefix(t.ctx, t.client, t.bucket, key, "delete", false, recursive)
		if err != nil {
			return err
		}
		targets = append(targets, pt)
		fs := files(pt.affected)
		nFiles += len(fs)
		if recursive {
			items = append(items, fmt.Sprintf("%s*; %s, %s", pt.key, count(len(fs), "object", "objects"), humanBytes(totalSize(pt.affected))))
			for i, o := range fs {
				if i == 5 {
					items = append(items, fmt.Sprintf("  … and %d more", len(fs)-5))
					break
				}
				items = append(items, "  "+o.Key)
			}
		} else {
			items = append(items, pt.key)
		}
	}
	what := count(nFiles, "object", "objects")
	if nFiles == 0 {
		what = count(len(targets), "empty folder", "empty folders")
	}
	if err := confirmDestructive(cmd, t.client, d.interactive, yes, destructive{
		verb: "permanently delete", what: what, target: "bucket " + t.bucket.Name, items: items,
	}); err != nil {
		return err
	}
	check := "lyngbak buckets ls " + t.bucket.Name
	for _, pt := range targets {
		if err := deletePrefix(t.ctx, t.client, t.bucket.UUID, pt); err != nil {
			return maybeDone(err, "deleted", check)
		}
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Deleted %s from bucket %s.\n", what, t.bucket.Name)
	return nil
}

// deletePrefix deletes pt, repeating while objects remain: the API removes
// at most serverBatchLimit per request.
func deletePrefix(ctx context.Context, client *api.Client, uuid string, pt prefixTarget) error {
	rounds := len(pt.affected)/serverBatchLimit + 1
	for i := 0; i < rounds; i++ {
		if err := client.DeleteObject(ctx, uuid, pt.key); err != nil {
			return err
		}
		if !pt.folder {
			return nil
		}
		left, err := client.ListObjects(ctx, uuid, api.ListObjectsOptions{Prefix: pt.key, Limit: 1})
		if err != nil {
			return err
		}
		if len(left.Objects) == 0 {
			return nil
		}
	}
	return exit.New(exit.CodeGeneral, fmt.Sprintf("objects under %q remain after deleting; run the command again", pt.key))
}

func (d bucketsDeps) newMvCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mv BUCKET/KEY NEW_KEY",
		Short: "Rename an object or folder within a bucket",
		Long: "Rename an object, or a folder with everything in it, within its bucket.\n" +
			"NEW_KEY is a key in the same bucket, without the bucket name. An existing\n" +
			"NEW_KEY is refused. Lyngbak's API renames by prefix, so renaming a.txt while\n" +
			"a.txt.bak exists is refused instead of renaming both.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ident, key, err := parseObjectRef(args[0])
			if err != nil {
				return err
			}
			newKey := strings.TrimPrefix(args[1], "/")
			if key == "" || newKey == "" {
				return exit.New(exit.CodeUsage, "name the object and its new key: lyngbak buckets mv BUCKET/KEY NEW_KEY")
			}
			t, err := d.objectTarget(cmd, ident)
			if err != nil {
				return err
			}
			if strings.HasPrefix(newKey, t.bucket.Name+"/") {
				return exit.New(exit.CodeUsage, fmt.Sprintf("NEW_KEY %q starts with the bucket name; keys do not include it: lyngbak buckets mv %s %s", newKey, args[0], strings.TrimPrefix(newKey, t.bucket.Name+"/")))
			}
			pt, err := resolvePrefix(t.ctx, t.client, t.bucket, key, "rename", true, false)
			if err != nil {
				return err
			}
			if pt.folder && !strings.HasSuffix(newKey, "/") {
				newKey += "/"
			}
			if pt.key == newKey {
				fmt.Fprintf(cmd.OutOrStdout(), "%q already has that key; nothing to rename.\n", pt.key)
				return nil
			}
			if pt.folder && strings.HasPrefix(newKey, pt.key) {
				return exit.New(exit.CodeUsage, fmt.Sprintf("cannot move %q into itself", pt.key))
			}
			if len(pt.affected) > serverBatchLimit {
				return exit.New(exit.CodeUsage, fmt.Sprintf("%q holds %d objects; Lyngbak's API renames at most %d at once, so it would be left half renamed", pt.key, len(pt.affected), serverBatchLimit))
			}
			if err := t.client.RenameObject(t.ctx, t.bucket.UUID, pt.key, newKey); err != nil {
				return maybeDone(err, "renamed", "lyngbak buckets ls "+folderRef(t.bucket.Name, newKey))
			}
			what := ""
			if pt.folder {
				what = fmt.Sprintf(" (%s)", count(len(files(pt.affected)), "object", "objects"))
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Renamed %s to %s in bucket %s%s.\n", pt.key, newKey, t.bucket.Name, what)
			return nil
		},
	}
}

func (d bucketsDeps) newMkdirCmd() *cobra.Command {
	return &cobra.Command{
		Use:           "mkdir BUCKET/PATH",
		Short:         "Create a folder in a bucket",
		Long:          "Create an empty folder (an object whose key ends in \"/\"). An existing\nfolder is refused.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ident, p, err := parseObjectRef(args[0])
			if err != nil {
				return err
			}
			if strings.Trim(p, "/") == "" {
				return exit.New(exit.CodeUsage, "name the folder: lyngbak buckets mkdir BUCKET/PATH")
			}
			if !strings.HasSuffix(p, "/") {
				p += "/"
			}
			t, err := d.objectTarget(cmd, ident)
			if err != nil {
				return err
			}
			if err := t.client.CreateFolder(t.ctx, t.bucket.UUID, p); err != nil {
				return maybeDone(err, "created", "lyngbak buckets ls "+t.bucket.Name+"/"+p)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Created folder %s in bucket %s.\n", p, t.bucket.Name)
			return nil
		},
	}
}

// cpFlags are the flags of `buckets cp`.
type cpFlags struct {
	contentType string
	recursive   bool
	yes         bool
}

func (d bucketsDeps) newCpCmd() *cobra.Command {
	var f cpFlags
	cmd := &cobra.Command{
		Use:   "cp SOURCE DEST",
		Short: "Upload or download objects",
		Long: "Copy between a local path and a bucket:\n\n" +
			"  lyngbak buckets cp FILE BUCKET/KEY     upload (a KEY ending in \"/\" or empty\n" +
			"                                        keeps the file name)\n" +
			"  lyngbak buckets cp - BUCKET/KEY        upload stdin\n" +
			"  lyngbak buckets cp -r DIR BUCKET/PREFIX upload a directory's files under PREFIX\n" +
			"  lyngbak buckets cp BUCKET/KEY FILE     download (into FILE, or into a directory)\n" +
			"  lyngbak buckets cp BUCKET/KEY -        download to stdout\n\n" +
			"An existing local SOURCE is uploaded; otherwise SOURCE is read as BUCKET/KEY.\n" +
			"Overwriting objects that exist asks first; --yes skips the prompt (required\n" +
			"without a terminal). A download is written to a temporary file and renamed\n" +
			"into place, so a failed transfer leaves no partial file. Objects are at most\n" +
			"5 GiB. The content type comes from --content-type or the file extension.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			src, dst := args[0], args[1]
			upload := src == "-"
			if !upload {
				if _, err := os.Stat(src); err == nil {
					upload = true
				}
			}
			if upload {
				return d.upload(cmd, src, dst, f)
			}
			if f.recursive {
				return exit.New(exit.CodeUsage, fmt.Sprintf("no local directory %q; --recursive uploads a directory; downloading a folder is not supported", src))
			}
			if cmd.Flags().Changed("content-type") {
				return exit.New(exit.CodeUsage, "--content-type applies to uploads")
			}
			return d.download(cmd, src, dst)
		},
	}
	cmd.Flags().StringVar(&f.contentType, "content-type", "", "Content type of uploaded objects (default: from the file extension)")
	cmd.Flags().BoolVarP(&f.recursive, "recursive", "r", false, "Upload every file under a directory")
	cmd.Flags().BoolVarP(&f.yes, "yes", "y", false, "Overwrite existing objects without asking")
	return cmd
}

// localUpload is one file to upload.
type localUpload struct {
	path string // "" for stdin, spooled to a temporary file first
	key  string
	size int64
}

func (d bucketsDeps) upload(cmd *cobra.Command, src, dst string, f cpFlags) error {
	ident, key, err := parseObjectRef(dst)
	if err != nil {
		return err
	}
	var uploads []localUpload
	switch {
	case src == "-":
		if key == "" || strings.HasSuffix(key, "/") {
			return exit.New(exit.CodeUsage, "name the object when uploading stdin: lyngbak buckets cp - BUCKET/KEY")
		}
		if f.recursive {
			return exit.New(exit.CodeUsage, "--recursive uploads a directory, not stdin")
		}
		uploads = []localUpload{{key: key}}
	default:
		info, err := os.Stat(src)
		if err != nil {
			return exit.Wrap(exit.CodeUsage, err)
		}
		if info.IsDir() {
			if !f.recursive {
				return exit.New(exit.CodeUsage, fmt.Sprintf("%s is a directory; pass --recursive to upload its files", src))
			}
			if uploads, err = dirUploads(cmd.ErrOrStderr(), src, key); err != nil {
				return err
			}
			if len(uploads) == 0 {
				return exit.New(exit.CodeUsage, fmt.Sprintf("%s has no files to upload", src))
			}
		} else {
			if !info.Mode().IsRegular() {
				return exit.New(exit.CodeUsage, fmt.Sprintf("%s is not a regular file", src))
			}
			if key == "" || strings.HasSuffix(key, "/") {
				key += filepath.Base(src)
			}
			uploads = []localUpload{{path: src, key: key, size: info.Size()}}
		}
	}
	for _, u := range uploads {
		if u.size > api.MaxUploadSize {
			return exit.New(exit.CodeUsage, fmt.Sprintf("%s is %s; Lyngbak accepts objects up to 5 GiB", u.path, humanBytes(u.size)))
		}
	}

	t, err := d.objectTarget(cmd, ident)
	if err != nil {
		return err
	}
	if err := d.confirmOverwrite(cmd, t, uploads, key, src != "-" && f.recursive, f.yes); err != nil {
		return err
	}
	tr := d.newTransfer()
	out, errOut := cmd.OutOrStdout(), cmd.ErrOrStderr()
	var total int64
	for i, u := range uploads {
		n, err := d.uploadOne(cmd, t, tr, u, f.contentType)
		if err != nil {
			if len(uploads) > 1 {
				return withCode(err, "upload %s (uploaded %d of %d files before it)", u.key, i, len(uploads))
			}
			return withCode(err, "upload %s", u.key)
		}
		total += n
		if len(uploads) > 1 {
			fmt.Fprintf(errOut, "  %s\n", u.key)
		}
	}
	if len(uploads) == 1 {
		fmt.Fprintf(out, "Uploaded %s (%s) to bucket %s.\n", uploads[0].key, humanBytes(total), t.bucket.Name)
		return nil
	}
	fmt.Fprintf(out, "Uploaded %s (%s) to bucket %s.\n", count(len(uploads), "file", "files"), humanBytes(total), t.bucket.Name)
	return nil
}

// dirUploads lists the regular files under dir with their keys under
// prefix. Symbolic links and other non-regular files are skipped, with a
// note.
func dirUploads(errOut io.Writer, dir, prefix string) ([]localUpload, error) {
	if prefix != "" && !strings.HasSuffix(prefix, "/") {
		prefix += "/"
	}
	var out []localUpload
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() {
			return nil
		}
		if !e.Type().IsRegular() {
			fmt.Fprintf(errOut, "Skipping %s (not a regular file).\n", p)
			return nil
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		out = append(out, localUpload{path: p, key: prefix + filepath.ToSlash(rel), size: info.Size()})
		return nil
	})
	if err != nil {
		return nil, exit.Wrap(exit.CodeUsage, fmt.Errorf("read %s: %w", dir, err))
	}
	return out, nil
}

// confirmOverwrite asks before replacing objects that exist.
func (d bucketsDeps) confirmOverwrite(cmd *cobra.Command, t *objectTarget, uploads []localUpload, prefix string, recursive, yes bool) error {
	existing := map[string]bool{}
	if recursive {
		entries, err := walk(t.ctx, t.client, t.bucket.UUID, prefix)
		if err != nil {
			return err
		}
		for _, o := range entries {
			existing[o.Key] = true
		}
	} else {
		ok, err := objectExists(t.ctx, t.client, t.bucket.UUID, uploads[0].key)
		if err != nil {
			return err
		}
		existing[uploads[0].key] = ok
	}
	var replaced []string
	for _, u := range uploads {
		if existing[u.key] {
			replaced = append(replaced, u.key)
		}
	}
	if len(replaced) == 0 {
		return nil
	}
	if len(replaced) > 20 {
		replaced = append(replaced[:20], fmt.Sprintf("… and %d more", len(replaced)-20))
	}
	return confirmDestructive(cmd, t.client, d.interactive, yes, destructive{
		verb: "overwrite", what: count(len(replaced), "object", "objects"), prep: "in", target: "bucket " + t.bucket.Name, items: replaced,
	})
}

// uploadOne uploads one file, or stdin spooled to a temporary file so its
// size is known before the URL is signed.
func (d bucketsDeps) uploadOne(cmd *cobra.Command, t *objectTarget, tr *api.Transfer, u localUpload, contentType string) (int64, error) {
	var file *os.File
	if u.path == "" {
		spool, err := os.CreateTemp("", "lyngbak-upload-*")
		if err != nil {
			return 0, exit.Wrap(exit.CodeGeneral, fmt.Errorf("buffer stdin: %w", err))
		}
		defer os.Remove(spool.Name())
		defer spool.Close()
		n, err := io.Copy(spool, io.LimitReader(cmd.InOrStdin(), api.MaxUploadSize+1))
		if err != nil {
			return 0, exit.Wrap(exit.CodeGeneral, fmt.Errorf("read stdin: %w", err))
		}
		if n > api.MaxUploadSize {
			return 0, exit.New(exit.CodeUsage, "stdin is larger than 5 GiB; Lyngbak accepts objects up to 5 GiB")
		}
		if _, err := spool.Seek(0, io.SeekStart); err != nil {
			return 0, exit.Wrap(exit.CodeGeneral, fmt.Errorf("buffer stdin: %w", err))
		}
		file, u.size = spool, n
	} else {
		f, err := os.Open(u.path)
		if err != nil {
			return 0, exit.Wrap(exit.CodeUsage, err)
		}
		defer f.Close()
		file = f
	}
	ctype := contentTypeFor(u.key, contentType)
	signed, err := t.client.UploadURL(t.ctx, t.bucket.UUID, u.key, u.size, ctype)
	if err != nil {
		return 0, err
	}
	p := newProgress(cmd.ErrOrStderr(), "Uploading "+u.key)
	if err := tr.Upload(t.ctx, signed, file, u.size, ctype, func(n int64) { p.update(n, u.size) }); err != nil {
		return 0, err
	}
	return u.size, nil
}

func contentTypeFor(key, flag string) string {
	if c := strings.TrimSpace(flag); c != "" {
		return c
	}
	if c := mime.TypeByExtension(path.Ext(key)); c != "" {
		return c
	}
	return "application/octet-stream"
}

func (d bucketsDeps) download(cmd *cobra.Command, src, dst string) error {
	ident, key, err := parseObjectRef(src)
	if err != nil {
		return err
	}
	if key == "" && !strings.Contains(src, "/") {
		return exit.New(exit.CodeNotFound, fmt.Sprintf("no local file %q (an object is BUCKET/KEY)", src))
	}
	if key == "" || strings.HasSuffix(key, "/") {
		return exit.New(exit.CodeUsage, fmt.Sprintf("%q is not an object; cp downloads one object; list a folder with: lyngbak buckets ls %s", src, src))
	}
	t, err := d.objectTarget(cmd, ident)
	if err != nil {
		if exitCodeOf(err) == exit.CodeNotFound {
			return exit.New(exit.CodeNotFound, fmt.Sprintf("no local file %q, and %v", src, err))
		}
		return err
	}
	signed, err := t.client.DownloadURL(t.ctx, t.bucket.UUID, key)
	if err != nil {
		return withCode(err, "download %s", key)
	}
	fixPublicURL(signed, key)
	tr := d.newTransfer()

	if dst == "-" {
		p := newProgress(cmd.ErrOrStderr(), "Downloading "+key)
		if _, err := tr.Download(t.ctx, signed, cmd.OutOrStdout(), p.update); err != nil {
			return withCode(err, "download %s", key)
		}
		return nil
	}
	if info, err := os.Stat(dst); (err == nil && info.IsDir()) || strings.HasSuffix(dst, string(os.PathSeparator)) || strings.HasSuffix(dst, "/") {
		dst = filepath.Join(dst, path.Base(key))
	}
	n, err := downloadToFile(t.ctx, tr, signed, dst, newProgress(cmd.ErrOrStderr(), "Downloading "+key))
	if err != nil {
		return withCode(err, "download %s", key)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Downloaded %s (%s) to %s.\n", key, humanBytes(n), dst)
	return nil
}

// downloadToFile writes the object to a temporary file beside dst and
// renames it over dst only when the whole object arrived.
func downloadToFile(ctx context.Context, tr *api.Transfer, u *api.PresignedURL, dst string, p *progress) (int64, error) {
	tmp, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".lyngbak-*")
	if err != nil {
		return 0, exit.Wrap(exit.CodeGeneral, fmt.Errorf("create %s: %w", dst, err))
	}
	done := false
	defer func() {
		if !done {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	n, err := tr.Download(ctx, u, tmp, p.update)
	if err != nil {
		return 0, err
	}
	mode := fs.FileMode(0o644)
	if info, err := os.Stat(dst); err == nil {
		mode = info.Mode().Perm()
	}
	if err := tmp.Chmod(mode); err != nil {
		return 0, exit.Wrap(exit.CodeGeneral, fmt.Errorf("write %s: %w", dst, err))
	}
	if err := tmp.Close(); err != nil {
		return 0, exit.Wrap(exit.CodeGeneral, fmt.Errorf("write %s: %w", dst, err))
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		_ = os.Remove(tmp.Name())
		done = true
		return 0, exit.Wrap(exit.CodeGeneral, fmt.Errorf("write %s: %w", dst, err))
	}
	done = true
	return n, nil
}

// folderRef is BUCKET/FOLDER/ for the folder holding key, or BUCKET at the
// top level.
func folderRef(bucket, key string) string {
	dir := path.Dir(strings.TrimSuffix(key, "/"))
	if dir == "." || dir == "/" {
		return bucket
	}
	return bucket + "/" + dir + "/"
}

// fixPublicURL escapes the key of a public bucket's URL, which the server
// joins unescaped ("<public endpoint>/<key>"); a signed URL is left alone.
func fixPublicURL(u *api.PresignedURL, key string) {
	if u.ExpiresAt != "" || !strings.HasSuffix(u.URL, "/"+key) {
		return
	}
	segs := strings.Split(key, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	u.URL = strings.TrimSuffix(u.URL, key) + strings.Join(segs, "/")
}

// progress reports a large transfer on stderr every few seconds.
type progress struct {
	w     io.Writer
	label string
	last  time.Time
}

func newProgress(w io.Writer, label string) *progress {
	return &progress{w: w, label: label, last: time.Now()}
}

// update reports n of total bytes (total -1 when unknown).
func (p *progress) update(n, total int64) {
	large := total >= transferProgressMin || (total < 0 && n >= transferProgressMin)
	if !large || time.Since(p.last) < transferProgressEvery {
		return
	}
	p.last = time.Now()
	if total > 0 {
		fmt.Fprintf(p.w, "%s: %s of %s (%d%%)\n", p.label, humanBytes(n), humanBytes(total), n*100/total)
		return
	}
	fmt.Fprintf(p.w, "%s: %s\n", p.label, humanBytes(n))
}
