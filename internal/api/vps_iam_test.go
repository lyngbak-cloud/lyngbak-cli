// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestCreateVPSAccessKeyIsSentOnceWithoutAKeyEvenWhenTheAnswerIsLost(t *testing.T) {
	var mu sync.Mutex
	var keys []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		keys = append(keys, r.Header.Get(IdempotencyHeader))
		mu.Unlock()
		conn, _, _ := w.(http.Hijacker).Hijack()
		_ = conn.Close()
	}))
	defer srv.Close()

	_, err := NewClient("t", WithBaseURL(srv.URL)).CreateVPSAccessKey(context.Background(), "ci", "arn:aws:iam::aws:policy/ReadOnlyAccess")

	if err == nil || !strings.Contains(err.Error(), maybeDone) {
		t.Fatalf("err = %v, want it to say the key may have been made", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(keys) != 1 || keys[0] != "" {
		t.Errorf("keys = %q, want one request with no %s", keys, IdempotencyHeader)
	}
}
