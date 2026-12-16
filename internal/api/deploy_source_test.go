// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package api

import (
	"bytes"
	"context"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDeployAppSource(t *testing.T) {
	archive := []byte("\x1f\x8bsource")
	var gotPath, gotField, gotFilename, gotPartType string
	var gotData []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.Method + " " + r.URL.Path
		_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil {
			t.Errorf("Content-Type = %q", r.Header.Get("Content-Type"))
			return
		}
		p, err := multipart.NewReader(r.Body, params["boundary"]).NextPart()
		if err != nil {
			t.Errorf("NextPart: %v", err)
			return
		}
		gotField, gotFilename, gotPartType = p.FormName(), p.FileName(), p.Header.Get("Content-Type")
		gotData, _ = io.ReadAll(p)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"uuid":"d-1","state":"pending"}`))
	}))
	defer srv.Close()

	d, err := NewClient("tok", WithBaseURL(srv.URL)).DeployAppSource(context.Background(), "a-1", bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatalf("DeployAppSource: %v", err)
	}
	if d.UUID != "d-1" || d.State != "pending" {
		t.Errorf("deployment = %+v", d)
	}
	if gotPath != "POST /apps/a-1/deploy/source" {
		t.Errorf("request = %s", gotPath)
	}
	if gotField != "archive" || gotFilename != "source.tar.gz" || gotPartType != "application/gzip" {
		t.Errorf("part = field %q file %q type %q", gotField, gotFilename, gotPartType)
	}
	if !bytes.Equal(gotData, archive) {
		t.Errorf("uploaded %q, want %q", gotData, archive)
	}
}

func TestDeployAppSourceRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = w.Write([]byte(`{"error":"The archive must be a .tar.gz or a .zip file"}`))
	}))
	defer srv.Close()

	_, err := NewClient("tok", WithBaseURL(srv.URL)).DeployAppSource(context.Background(), "a-1", bytes.NewReader([]byte("x")), 1)
	if err == nil || !bytes.Contains([]byte(err.Error()), []byte(".tar.gz or a .zip")) {
		t.Fatalf("err = %v", err)
	}
}
