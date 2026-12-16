// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

func TestStreamEventsParsesFrames(t *testing.T) {
	const body = "retry: 300\n\n" +
		": keep-alive\n\n" +
		"event: tick\ndata: {\"n\":1}\n\n" +
		"data: {\"n\":2}\n\n" +
		"event: tock\ndata: {\"n\":99}\n\n" +
		"event: tick\r\ndata: {\"n\":\r\ndata: 3}\r\n\r\n" +
		"event: tick\ndata: {\"n\":4}"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "text/event-stream" || r.URL.Path != "/x" {
			t.Errorf("request %s accept=%q", r.URL.Path, r.Header.Get("Accept"))
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL))
	var got []int
	err := streamEvents(c, context.Background(), "/x", "tick", "tick", func(ev struct{ N int }) error {
		got = append(got, ev.N)
		return nil
	})
	if err != nil {
		t.Fatalf("streamEvents: %v", err)
	}
	if len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 3 {
		t.Errorf("events = %v, want [1 2 3] (other event names and the unterminated last event dropped)", got)
	}
}

func TestStreamEventsInvalidJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("event: tick\ndata: not json\n\n"))
	}))
	defer srv.Close()
	c := NewClient("tok", WithBaseURL(srv.URL))
	err := streamEvents(c, context.Background(), "/x", "tick", "tick", func(struct{}) error { return nil })
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeGeneral || !strings.Contains(err.Error(), "decode tick event") {
		t.Errorf("err = %v, want an invalid-response error", err)
	}
}
