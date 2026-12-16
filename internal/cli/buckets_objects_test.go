// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// objectStore is the content of bucket b-1, shared by the fake API (which
// lists, renames and deletes like the real one) and the fake storage
// server (which takes and serves bodies at signed URLs).
type objectStore struct {
	mu       sync.Mutex
	objects  map[string][]byte
	ctypes   map[string]string
	headers  []http.Header // requests that reached storage
	failGet  bool          // storage drops GETs half way
	storage  *httptest.Server
	deletes  int
	pageSize int // forces small pages when > 0
}

func (s *objectStore) put(key, body string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.objects[key] = []byte(body)
}

func (s *objectStore) keys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ks []string
	for k := range s.objects {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func (s *objectStore) get(key string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.objects[key]
	return string(b), ok
}

// setupObjects starts the fake API with an object store and a fake storage
// server behind its signed URLs.
func setupObjects(t *testing.T) (*bucketsServer, *objectStore) {
	t.Helper()
	srv := setupBuckets(t)
	st := &objectStore{objects: map[string][]byte{}, ctypes: map[string]string{}}
	st.storage = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		st.headers = append(st.headers, r.Header.Clone())
		failGet := st.failGet
		st.mu.Unlock()
		if r.URL.Query().Get("X-Amz-Signature") != "sig" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		key := strings.TrimPrefix(r.URL.Path, "/b-1/")
		switch r.Method {
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			st.mu.Lock()
			st.objects[key] = b
			st.ctypes[key] = r.Header.Get("Content-Type")
			st.mu.Unlock()
		case http.MethodGet:
			body, ok := st.get(key)
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`<Error><Code>NoSuchKey</Code><Message>The specified key does not exist.</Message></Error>`))
				return
			}
			if failGet {
				w.Header().Set("Content-Length", strconv.Itoa(len(body)+100))
				_, _ = w.Write([]byte(body))
				return
			}
			_, _ = w.Write([]byte(body))
		}
	}))
	t.Cleanup(st.storage.Close)
	srv.objects = func(w http.ResponseWriter, r *http.Request, body []byte) { st.serve(t, w, r, body) }
	return srv, st
}

func (s *objectStore) signed(key string) string {
	return s.storage.URL + "/b-1/" + url.PathEscape(key) + "?X-Amz-Signature=sig"
}

func (s *objectStore) serve(t *testing.T, w http.ResponseWriter, r *http.Request, body []byte) {
	const base = "/buckets/b-1/objects/"
	var in struct {
		Key         string `json:"key"`
		ContentType string `json:"content_type"`
		FolderPath  string `json:"folder_path"`
		NewKey      string `json:"new_key"`
	}
	_ = json.Unmarshal(body, &in)
	switch {
	case r.Method == http.MethodGet && r.URL.Path == base+"list":
		s.list(w, r)
	case r.Method == http.MethodPost && r.URL.Path == base+"upload_url":
		_, _ = fmt.Fprintf(w, `{"url":%q,"expires_at":"2026-11-29T11:00:00Z"}`, s.signed(in.Key))
	case r.Method == http.MethodPost && r.URL.Path == base+"download_url":
		_, _ = fmt.Fprintf(w, `{"url":%q,"expires_at":"2026-11-29T11:00:00Z"}`, s.signed(in.Key))
	case r.Method == http.MethodPost && r.URL.Path == base+"create_folder":
		s.put(in.FolderPath, "")
		_, _ = w.Write([]byte(`{"message":"Folder created successfully"}`))
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, base):
		key := strings.TrimPrefix(r.URL.Path, base)
		s.mu.Lock()
		s.deletes++
		n := 0
		for _, k := range sortedKeys(s.objects) {
			if strings.HasPrefix(k, key) && n < 1000 {
				delete(s.objects, k)
				n++
			}
		}
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/rename"):
		key := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, base), "/rename")
		s.mu.Lock()
		for _, k := range sortedKeys(s.objects) {
			if strings.HasPrefix(k, key) {
				s.objects[strings.Replace(k, key, in.NewKey, 1)] = s.objects[k]
				delete(s.objects, k)
			}
		}
		s.mu.Unlock()
		_, _ = w.Write([]byte(`{"key":"` + in.NewKey + `"}`))
	default:
		t.Errorf("unexpected objects request: %s %s", r.Method, r.URL.Path)
		http.Error(w, "unexpected", http.StatusNotFound)
	}
}

func sortedKeys(m map[string][]byte) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// list mimics list_objects_v2 with delimiter "/": one level, keys and
// common prefixes in order, paged by an offset cursor, folders first.
func (s *objectStore) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	prefix := q.Get("prefix")
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit == 0 {
		limit = 100
	}
	s.mu.Lock()
	if s.pageSize > 0 && s.pageSize < limit {
		limit = s.pageSize
	}
	type entry struct {
		key    string
		folder bool
		size   int
	}
	seen := map[string]bool{}
	var all []entry
	for _, k := range sortedKeys(s.objects) {
		if !strings.HasPrefix(k, prefix) || k == prefix {
			continue
		}
		rest := strings.TrimPrefix(k, prefix)
		if i := strings.Index(rest, "/"); i >= 0 {
			p := prefix + rest[:i+1]
			if !seen[p] {
				seen[p] = true
				all = append(all, entry{key: p, folder: true})
			}
			continue
		}
		all = append(all, entry{key: k, size: len(s.objects[k])})
	}
	s.mu.Unlock()
	start, _ := strconv.Atoi(q.Get("cursor"))
	end := start + limit
	more := end < len(all)
	if end > len(all) {
		end = len(all)
	}
	page := all[start:end]
	sort.SliceStable(page, func(i, j int) bool { return page[i].folder && !page[j].folder })
	var objs []string
	for _, e := range page {
		name := e.key[strings.LastIndex(strings.TrimSuffix(e.key, "/"), "/")+1:]
		if e.folder {
			objs = append(objs, fmt.Sprintf(`{"key":%q,"name":%q,"is_folder":true,"size":0,"last_modified":null,"content_type":"folder"}`, e.key, name))
		} else {
			objs = append(objs, fmt.Sprintf(`{"key":%q,"name":%q,"is_folder":false,"size":%d,"last_modified":"2026-11-29T10:00:00Z","content_type":"text/plain"}`, e.key, name, e.size))
		}
	}
	cursor := "null"
	if more {
		cursor = strconv.Quote(strconv.Itoa(end))
	}
	_, _ = fmt.Fprintf(w, `{"objects":[%s],"current_path":%q,"has_more":%v,"next_cursor":%s}`, strings.Join(objs, ","), prefix, more, cursor)
}

func TestBucketsLsObjects(t *testing.T) {
	srv, st := setupObjects(t)
	for _, k := range []string{"a.txt", "dir/b.txt", "dir/sub/c.txt", "z.bin"} {
		st.put(k, "xx")
	}
	r := runBucketsCmd(t, []string{"ls", "bucket-abc"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("ls: %v", r.err)
	}
	want := []string{"KEY SIZE MODIFIED", "dir/ 0B -", "a.txt 2B 2026-11-29T10:00:00Z", "z.bin 2B 2026-11-29T10:00:00Z"}
	if got := tableRows(r.stdout); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rows =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	r = runBucketsCmd(t, []string{"list", "assets/dir/"}, srv.URL, false, "")
	if got := tableRows(r.stdout); r.err != nil || len(got) != 3 || !strings.HasPrefix(got[1], "dir/sub/") || !strings.HasPrefix(got[2], "dir/b.txt") {
		t.Errorf("err = %v, rows = %v", r.err, got)
	}
}

func TestBucketsLsPages(t *testing.T) {
	srv, st := setupObjects(t)
	for i := 0; i < 5; i++ {
		st.put(fmt.Sprintf("f%d", i), "x")
	}
	r := runBucketsCmd(t, []string{"ls", "bucket-abc", "--limit", "2"}, srv.URL, false, "")
	if got := tableRows(r.stdout); r.err != nil || len(got) != 3 || !strings.Contains(r.stderr, "--all") {
		t.Fatalf("err = %v, rows = %v, stderr = %q", r.err, got, r.stderr)
	}
	r = runBucketsCmd(t, []string{"ls", "bucket-abc", "--limit", "2", "--all"}, srv.URL, false, "")
	if got := tableRows(r.stdout); r.err != nil || len(got) != 6 || strings.Contains(r.stderr, "--all") {
		t.Fatalf("err = %v, rows = %v, stderr = %q", r.err, got, r.stderr)
	}
}

func TestBucketsLsEmptyAndFlagsWithoutBucket(t *testing.T) {
	srv, _ := setupObjects(t)
	r := runBucketsCmd(t, []string{"ls", "bucket-abc/none/"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stdout, "No objects in bucket bucket-abc under \"none/\"") {
		t.Fatalf("err = %v, stdout = %q", r.err, r.stdout)
	}
	r = runBucketsCmd(t, []string{"ls", "--all"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage {
		t.Fatalf("exit = %d", r.exitCode)
	}
}

func writeFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func assertNoCredentialsAtStorage(t *testing.T, st *objectStore) {
	t.Helper()
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.headers) == 0 {
		t.Fatal("no request reached storage")
	}
	for _, h := range st.headers {
		if h.Get("Authorization") != "" || h.Get("X-Workspace-Id") != "" {
			t.Errorf("credentials sent to storage: %v", h)
		}
	}
}

func TestBucketsCpUploadAndDownload(t *testing.T) {
	srv, st := setupObjects(t)
	dir := t.TempDir()
	src := writeFile(t, dir, "report.json", `{"ok":true}`)

	r := runBucketsCmd(t, []string{"cp", src, "bucket-abc/docs/"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("upload: %v\n%s", r.err, r.stderr)
	}
	if got, ok := st.get("docs/report.json"); !ok || got != `{"ok":true}` {
		t.Fatalf("stored = %q %v; keys %v", got, ok, st.keys())
	}
	if st.ctypes["docs/report.json"] != "application/json" {
		t.Errorf("content type = %q", st.ctypes["docs/report.json"])
	}
	if !strings.Contains(srv.bodyOf("POST /buckets/b-1/objects/upload_url"), `"size":11`) {
		t.Errorf("upload_url body = %s", srv.bodyOf("POST /buckets/b-1/objects/upload_url"))
	}
	if strings.Contains(r.stdout+r.stderr, "X-Amz") || strings.Contains(r.stdout+r.stderr, st.storage.URL) {
		t.Errorf("signed URL printed: %s %s", r.stdout, r.stderr)
	}

	out := filepath.Join(dir, "copy.json")
	r = runBucketsCmd(t, []string{"cp", "bucket-abc/docs/report.json", out}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("download: %v", r.err)
	}
	if b, _ := os.ReadFile(out); string(b) != `{"ok":true}` {
		t.Errorf("downloaded = %q", b)
	}
	// Into a directory, keeping the object's name.
	sub := filepath.Join(dir, "into")
	_ = os.Mkdir(sub, 0o755)
	r = runBucketsCmd(t, []string{"cp", "bucket-abc/docs/report.json", sub}, srv.URL, false, "")
	if b, _ := os.ReadFile(filepath.Join(sub, "report.json")); r.err != nil || string(b) != `{"ok":true}` {
		t.Errorf("err = %v, downloaded = %q", r.err, b)
	}
	assertNoCredentialsAtStorage(t, st)
	for _, req := range srv.requests() {
		if !strings.HasSuffix(req, " ws="+testWorkspace) {
			t.Errorf("API request without the workspace: %s", req)
		}
	}
}

func TestBucketsCpStdinAndStdout(t *testing.T) {
	srv, st := setupObjects(t)
	r := runBucketsCmd(t, []string{"cp", "-", "bucket-abc/notes.txt", "--content-type", "text/markdown"}, srv.URL, false, "piped data")
	if r.err != nil {
		t.Fatalf("upload: %v", r.err)
	}
	if got, _ := st.get("notes.txt"); got != "piped data" || st.ctypes["notes.txt"] != "text/markdown" {
		t.Fatalf("stored = %q, type %q", got, st.ctypes["notes.txt"])
	}
	var out bytes.Buffer
	r = runBucketsCmdIn(t, []string{"cp", "bucket-abc/notes.txt", "-"}, srv.URL, false, strings.NewReader(""), &out)
	if r.err != nil || out.String() != "piped data" {
		t.Fatalf("err = %v, stdout = %q", r.err, out.String())
	}
	r = runBucketsCmd(t, []string{"cp", "-", "bucket-abc/"}, srv.URL, false, "x")
	if r.exitCode != exit.CodeUsage {
		t.Fatalf("exit = %d", r.exitCode)
	}
}

func TestBucketsCpOverwriteConfirms(t *testing.T) {
	srv, st := setupObjects(t)
	st.put("a.txt", "old")
	src := writeFile(t, t.TempDir(), "a.txt", "new")
	r := runBucketsCmd(t, []string{"cp", src, "bucket-abc/a.txt"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage || !strings.Contains(r.stderr, "About to overwrite 1 object in bucket bucket-abc") {
		t.Fatalf("exit = %d, stderr = %q", r.exitCode, r.stderr)
	}
	if got, _ := st.get("a.txt"); got != "old" {
		t.Fatalf("overwritten without consent: %q", got)
	}
	r = runBucketsCmd(t, []string{"cp", src, "bucket-abc/a.txt", "--yes"}, srv.URL, false, "")
	if got, _ := st.get("a.txt"); r.err != nil || got != "new" {
		t.Fatalf("err = %v, stored = %q", r.err, got)
	}
}

func TestBucketsCpRecursiveUpload(t *testing.T) {
	srv, st := setupObjects(t)
	dir := t.TempDir()
	writeFile(t, dir, "index.html", "<html>")
	writeFile(t, dir, "css/site.css", "body{}")
	st.put("site/index.html", "old")
	r := runBucketsCmd(t, []string{"cp", "-r", dir, "bucket-abc/site"}, srv.URL, true, "y\n")
	if r.err != nil {
		t.Fatalf("upload: %v\n%s", r.err, r.stderr)
	}
	if !strings.Contains(r.stderr, "site/index.html") || !strings.Contains(r.stdout, "Uploaded 2 files") {
		t.Errorf("stdout = %q stderr = %q", r.stdout, r.stderr)
	}
	if got := strings.Join(st.keys(), ","); got != "site/css/site.css,site/index.html" {
		t.Errorf("keys = %s", got)
	}
	if st.ctypes["site/css/site.css"] != "text/css; charset=utf-8" {
		t.Errorf("css type = %q", st.ctypes["site/css/site.css"])
	}
	r = runBucketsCmd(t, []string{"cp", dir, "bucket-abc/site"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage {
		t.Fatalf("directory without --recursive: exit = %d", r.exitCode)
	}
}

func TestBucketsCpFailedDownloadLeavesNoFile(t *testing.T) {
	srv, st := setupObjects(t)
	st.put("big.bin", "partial content")
	dir := t.TempDir()
	dst := filepath.Join(dir, "big.bin")

	st.mu.Lock()
	st.failGet = true
	st.mu.Unlock()
	r := runBucketsCmd(t, []string{"cp", "bucket-abc/big.bin", dst}, srv.URL, false, "")
	if r.err == nil || r.exitCode == 0 {
		t.Fatal("want a failure for a truncated download")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Errorf("left files behind: %v", entries)
	}

	// An existing file is kept as it was.
	writeFile(t, dir, "big.bin", "previous")
	_ = runBucketsCmd(t, []string{"cp", "bucket-abc/big.bin", dst}, srv.URL, false, "")
	if b, _ := os.ReadFile(dst); string(b) != "previous" {
		t.Errorf("existing file changed: %q", b)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("left files behind: %v", entries)
	}
}

func TestBucketsCpMissingObject(t *testing.T) {
	srv, _ := setupObjects(t)
	dst := filepath.Join(t.TempDir(), "x")
	r := runBucketsCmd(t, []string{"cp", "bucket-abc/missing.txt", dst}, srv.URL, false, "")
	if r.exitCode != exit.CodeNotFound || !strings.Contains(r.err.Error(), "NoSuchKey") {
		t.Fatalf("exit = %d, err = %v", r.exitCode, r.err)
	}
	if _, err := os.Stat(dst); err == nil {
		t.Error("created a file for a missing object")
	}
	r = runBucketsCmd(t, []string{"cp", "no-such-file", "bucket-abc/x"}, srv.URL, false, "")
	if r.exitCode != exit.CodeNotFound || !strings.Contains(r.err.Error(), "no local file") {
		t.Fatalf("exit = %d, err = %v", r.exitCode, r.err)
	}
}

func TestBucketsCpProgress(t *testing.T) {
	srv, _ := setupObjects(t)
	oldMin, oldEvery := transferProgressMin, transferProgressEvery
	transferProgressMin, transferProgressEvery = 4, 0
	t.Cleanup(func() { transferProgressMin, transferProgressEvery = oldMin, oldEvery })
	src := writeFile(t, t.TempDir(), "f.bin", "0123456789")
	r := runBucketsCmd(t, []string{"cp", src, "bucket-abc/f.bin"}, srv.URL, false, "")
	if r.err != nil || !strings.Contains(r.stderr, "Uploading f.bin: 10B of 10B (100%)") {
		t.Fatalf("err = %v, stderr = %q", r.err, r.stderr)
	}
}

func TestBucketsRm(t *testing.T) {
	t.Run("one object after confirming", func(t *testing.T) {
		srv, st := setupObjects(t)
		st.put("a.txt", "x")
		st.put("b.txt", "x")
		r := runBucketsCmd(t, []string{"rm", "bucket-abc/a.txt"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || len(st.keys()) != 2 {
			t.Fatalf("exit = %d, keys = %v", r.exitCode, st.keys())
		}
		r = runBucketsCmd(t, []string{"rm", "bucket-abc/a.txt"}, srv.URL, true, "y\n")
		if r.err != nil || strings.Join(st.keys(), ",") != "b.txt" {
			t.Fatalf("err = %v, keys = %v", r.err, st.keys())
		}
		if !strings.Contains(srv.requests()[len(srv.requests())-1], "DELETE /buckets/b-1/objects/a.txt") {
			t.Errorf("requests = %v", srv.requests())
		}
	})
	t.Run("a key that prefixes others is refused", func(t *testing.T) {
		srv, st := setupObjects(t)
		st.put("a.txt", "x")
		st.put("a.txt.bak", "x")
		r := runBucketsCmd(t, []string{"rm", "bucket-abc/a.txt", "--yes"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "a.txt.bak") || len(st.keys()) != 2 {
			t.Fatalf("exit = %d, err = %v, keys = %v", r.exitCode, r.err, st.keys())
		}
	})
	t.Run("a folder needs --recursive", func(t *testing.T) {
		srv, st := setupObjects(t)
		st.put("dir/a", "x")
		st.put("dir2/b", "x")
		r := runBucketsCmd(t, []string{"rm", "bucket-abc/dir", "--yes"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "--recursive") {
			t.Fatalf("exit = %d, err = %v", r.exitCode, r.err)
		}
		r = runBucketsCmd(t, []string{"rm", "-r", "bucket-abc/dir/", "--yes"}, srv.URL, false, "")
		if r.err != nil || strings.Join(st.keys(), ",") != "dir2/b" {
			t.Fatalf("err = %v, keys = %v", r.err, st.keys())
		}
		if !strings.Contains(r.stderr, "dir/*; 1 object") || !strings.Contains(r.stdout, "Deleted 1 object") {
			t.Errorf("stdout = %q stderr = %q", r.stdout, r.stderr)
		}
	})
	t.Run("recursive repeats past the server's batch limit", func(t *testing.T) {
		srv, st := setupObjects(t)
		for i := 0; i < 1005; i++ {
			st.put(fmt.Sprintf("logs/%04d", i), "")
		}
		r := runBucketsCmd(t, []string{"rm", "-r", "bucket-abc/logs/", "--yes"}, srv.URL, false, "")
		if r.err != nil || len(st.keys()) != 0 || st.deletes != 2 {
			t.Fatalf("err = %v, left = %d, deletes = %d", r.err, len(st.keys()), st.deletes)
		}
		if !strings.Contains(r.stderr, "1005 objects") {
			t.Errorf("stderr = %q", r.stderr)
		}
	})
	t.Run("an empty folder", func(t *testing.T) {
		srv, st := setupObjects(t)
		st.put("empty/", "")
		r := runBucketsCmd(t, []string{"rm", "-r", "bucket-abc/empty/", "--yes"}, srv.URL, false, "")
		if r.err != nil || len(st.keys()) != 0 || !strings.Contains(r.stdout, "Deleted 1 empty folder") {
			t.Fatalf("err = %v, keys = %v, stdout = %q", r.err, st.keys(), r.stdout)
		}
	})
	t.Run("missing", func(t *testing.T) {
		srv, _ := setupObjects(t)
		r := runBucketsCmd(t, []string{"rm", "bucket-abc/nope", "--yes"}, srv.URL, false, "")
		if r.exitCode != exit.CodeNotFound {
			t.Fatalf("exit = %d", r.exitCode)
		}
	})
	t.Run("bucket only is refused", func(t *testing.T) {
		srv, _ := setupObjects(t)
		r := runBucketsCmd(t, []string{"rm", "-r", "bucket-abc", "--yes"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "buckets delete") || len(srv.requests()) != 0 {
			t.Fatalf("exit = %d, err = %v", r.exitCode, r.err)
		}
	})
}

func TestBucketsMv(t *testing.T) {
	t.Run("file", func(t *testing.T) {
		srv, st := setupObjects(t)
		st.put("dir/a.txt", "x")
		r := runBucketsCmd(t, []string{"mv", "bucket-abc/dir/a.txt", "dir/b.txt"}, srv.URL, false, "")
		if r.err != nil || strings.Join(st.keys(), ",") != "dir/b.txt" {
			t.Fatalf("err = %v, keys = %v", r.err, st.keys())
		}
		if !strings.Contains(srv.requests()[len(srv.requests())-1], "PUT /buckets/b-1/objects/dir%2Fa.txt/rename") {
			t.Errorf("requests = %v", srv.requests())
		}
	})
	t.Run("folder keeps its slash", func(t *testing.T) {
		srv, st := setupObjects(t)
		st.put("old/a", "x")
		st.put("old/b/c", "x")
		st.put("older", "x")
		r := runBucketsCmd(t, []string{"mv", "bucket-abc/old", "new"}, srv.URL, false, "")
		if r.err != nil || strings.Join(st.keys(), ",") != "new/a,new/b/c,older" {
			t.Fatalf("err = %v, keys = %v", r.err, st.keys())
		}
		if !strings.Contains(r.stdout, "Renamed old/ to new/ in bucket bucket-abc (2 objects)") {
			t.Errorf("stdout = %q", r.stdout)
		}
	})
	t.Run("a file renamed to a key extending its own", func(t *testing.T) {
		srv, st := setupObjects(t)
		st.put("a.txt", "x")
		r := runBucketsCmd(t, []string{"mv", "bucket-abc/a.txt", "a.txt.bak"}, srv.URL, false, "")
		if r.err != nil || strings.Join(st.keys(), ",") != "a.txt.bak" {
			t.Fatalf("err = %v, keys = %v", r.err, st.keys())
		}
	})
	t.Run("a folder moved into itself is refused", func(t *testing.T) {
		srv, st := setupObjects(t)
		st.put("old/a", "x")
		r := runBucketsCmd(t, []string{"mv", "bucket-abc/old/", "old/sub"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || !strings.Contains(r.err.Error(), "into itself") || len(srv.mutations()) != 0 {
			t.Fatalf("exit = %d, err = %v, mutations = %v", r.exitCode, r.err, srv.mutations())
		}
	})
	t.Run("a key that prefixes others is refused", func(t *testing.T) {
		srv, st := setupObjects(t)
		st.put("a.txt", "x")
		st.put("a.txt.bak", "x")
		r := runBucketsCmd(t, []string{"mv", "bucket-abc/a.txt", "b.txt"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
			t.Fatalf("exit = %d, mutations = %v", r.exitCode, srv.mutations())
		}
	})
	t.Run("a new key naming the bucket is refused", func(t *testing.T) {
		srv, st := setupObjects(t)
		st.put("a.txt", "x")
		r := runBucketsCmd(t, []string{"mv", "bucket-abc/a.txt", "bucket-abc/b.txt"}, srv.URL, false, "")
		if r.exitCode != exit.CodeUsage || len(srv.mutations()) != 0 {
			t.Fatalf("exit = %d, mutations = %v", r.exitCode, srv.mutations())
		}
		if !strings.Contains(r.err.Error(), "lyngbak buckets mv bucket-abc/a.txt b.txt") {
			t.Errorf("err = %v", r.err)
		}
	})
}

func TestBucketsMkdir(t *testing.T) {
	srv, st := setupObjects(t)
	r := runBucketsCmd(t, []string{"mkdir", "bucket-abc/photos/2026"}, srv.URL, false, "")
	if r.err != nil || srv.bodyOf("POST /buckets/b-1/objects/create_folder") != `{"folder_path":"photos/2026/"}` {
		t.Fatalf("err = %v, body = %s", r.err, srv.bodyOf("POST /buckets/b-1/objects/create_folder"))
	}
	if _, ok := st.get("photos/2026/"); !ok || !strings.Contains(r.stdout, "Created folder photos/2026/") {
		t.Errorf("keys = %v, stdout = %q", st.keys(), r.stdout)
	}
	r = runBucketsCmd(t, []string{"mkdir", "bucket-abc/"}, srv.URL, false, "")
	if r.exitCode != exit.CodeUsage {
		t.Fatalf("exit = %d", r.exitCode)
	}
}

func TestFixPublicURL(t *testing.T) {
	u := &api.PresignedURL{URL: "https://b.m2.eu-east-1.onmiget.com/dir/a b#1.txt", ExpiresAt: ""}
	fixPublicURL(u, "dir/a b#1.txt")
	if u.URL != "https://b.m2.eu-east-1.onmiget.com/dir/a%20b%231.txt" {
		t.Errorf("url = %s", u.URL)
	}
	signed := &api.PresignedURL{URL: "https://s3/x?X-Amz-Signature=s", ExpiresAt: "2026-11-29T11:00:00Z"}
	fixPublicURL(signed, "x")
	if signed.URL != "https://s3/x?X-Amz-Signature=s" {
		t.Errorf("signed url changed: %s", signed.URL)
	}
}

func TestFolderRef(t *testing.T) {
	cases := map[string]string{"a.txt": "b", "dir/a.txt": "b/dir/", "dir/sub/": "b/dir/"}
	for key, want := range cases {
		if got := folderRef("b", key); got != want {
			t.Errorf("folderRef(%q) = %q, want %q", key, got, want)
		}
	}
}

func TestBucketObjectsJSON(t *testing.T) {
	srv, _ := setupObjects(t)
	jsonMode(t)
	r := runBucketsCmd(t, []string{"ls", "bucket-abc"}, srv.URL, false, "")
	if r.err != nil {
		t.Fatalf("ls: %v", r.err)
	}
	jsonArray(t, r.stdout)
}
