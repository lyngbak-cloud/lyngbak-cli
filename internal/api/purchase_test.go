// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

func TestPostSendsOneIdempotencyKeyAndResendsItOnceWhenTheAnswerIsLost(t *testing.T) {
	var mu sync.Mutex
	var keys []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		keys = append(keys, r.Header.Get(IdempotencyHeader))
		first := len(keys) == 1
		mu.Unlock()
		if first {
			conn, _, _ := w.(http.Hijacker).Hijack()
			_ = conn.Close()
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	err := NewClient("t", WithBaseURL(srv.URL)).do(context.Background(), request{method: http.MethodPost, path: "/apps", in: map[string]string{"name": "a"}})

	if err != nil {
		t.Fatalf("do: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] {
		t.Errorf("keys = %q, want the same non-empty key twice", keys)
	}
}

func TestGetSendsNoIdempotencyKey(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(IdempotencyHeader) != "" {
			t.Errorf("GET carried %s", IdempotencyHeader)
		}
	}))
	defer srv.Close()

	if err := NewClient("t", WithBaseURL(srv.URL)).do(context.Background(), request{method: http.MethodGet, path: "/apps"}); err != nil {
		t.Fatalf("do: %v", err)
	}
}

func rejection(t *testing.T, status int, body string) error {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	return NewClient("t", WithBaseURL(srv.URL)).do(context.Background(), request{method: http.MethodPost, path: "/resources"})
}

func TestPurchaseOverBudgetNamesTheApprovalToFollow(t *testing.T) {
	err := rejection(t, http.StatusPaymentRequired, `{"type":"approval_required","error":"This purchase would take your budget past its limit.",`+
		`"approval_id":"ap-1","approval_status":"pending","approval_url":"https://app.lyngbak.com/approvals/ap-1","idempotency_key":"k"}`)

	var ae *APIError
	if !errors.As(err, &ae) || ae.ApprovalID != "ap-1" || !strings.Contains(err.Error(), "lyngbak approvals get ap-1") {
		t.Errorf("err = %v", err)
	}
}

func TestPurchaseAlreadyApprovedNamesThatApproval(t *testing.T) {
	err := rejection(t, http.StatusConflict, `{"error":"This purchase was already approved.","approval_id":"ap-2","approval_status":"approved"}`)

	if !strings.Contains(err.Error(), "lyngbak approvals get ap-2") || StatusCode(err) != http.StatusConflict {
		t.Errorf("err = %v", err)
	}
}

func TestOverBudgetWithoutAnApprovalHasNoFollowUp(t *testing.T) {
	err := rejection(t, http.StatusPaymentRequired, `{"type":"approval_required","error":"Five purchases are waiting already.","approval_url":null}`)

	if strings.Contains(err.Error(), "approvals get") {
		t.Errorf("err = %v", err)
	}
}

func TestWorkspaceTheLoginWasNotGivenSuggestsLoggingInAgain(t *testing.T) {
	err := rejection(t, http.StatusForbidden, `{"error":"This token may not act in this workspace. Its owner can add the workspace to it in their account settings."}`)

	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodePermissionDenied || !strings.Contains(err.Error(), "lyngbak login") {
		t.Errorf("err = %v", err)
	}
}

func slowPurchase(t *testing.T, stillRunningAnswers int, window time.Duration) (*httptest.Server, func() []string) {
	t.Helper()
	oldInterval, oldWindow := resendInterval, resendWindow
	resendInterval, resendWindow = time.Millisecond, window
	t.Cleanup(func() { resendInterval, resendWindow = oldInterval, oldWindow })
	var mu sync.Mutex
	var keys []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		keys = append(keys, r.Header.Get(IdempotencyHeader))
		n := len(keys)
		mu.Unlock()
		switch {
		case n == 1:
			time.Sleep(300 * time.Millisecond)
		case stillRunningAnswers < 0 || n <= stillRunningAnswers+1:
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"A request with this Idempotency-Key is still running"}`))
		default:
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"uuid":"r-1"}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(keys) }
}

func TestSlowPurchaseIsFollowedWithTheSameKeyUntilItAnswers(t *testing.T) {
	srv, keys := slowPurchase(t, 3, 30*time.Second)
	var out struct{ UUID string }
	c := NewClient("t", WithBaseURL(srv.URL), WithHTTPClient(&http.Client{Timeout: 100 * time.Millisecond}))

	err := c.do(context.Background(), request{method: http.MethodPost, path: "/resources", out: &out})

	if err != nil || out.UUID != "r-1" {
		t.Fatalf("do = %v, out %+v", err, out)
	}
	if got := keys(); len(got) != 5 || len(slices.Compact(got)) != 1 {
		t.Errorf("keys = %q, want one key five times", got)
	}
}

func TestPurchaseStillRunningAtTheEndWarnsBeforeRunningItAgain(t *testing.T) {
	srv, _ := slowPurchase(t, -1, 50*time.Millisecond)
	c := NewClient("t", WithBaseURL(srv.URL), WithHTTPClient(&http.Client{Timeout: 100 * time.Millisecond}))

	err := c.do(context.Background(), request{method: http.MethodPost, path: "/resources"})

	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeNetwork || !strings.Contains(err.Error(), "check before running this again") {
		t.Fatalf("err = %v", err)
	}
}

func TestUnreachableAPIDoesNotSayThePurchaseMayHaveGoneThrough(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()

	err := NewClient("t", WithBaseURL(srv.URL)).do(context.Background(), request{method: http.MethodPost, path: "/resources"})

	if err == nil || strings.Contains(err.Error(), "gone through") {
		t.Fatalf("err = %v", err)
	}
}
