// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/loki"
)

// fakeLoki is a scripted loki.Querier. batches[i] is returned on the i-th
// QueryRange call. In one-shot tests the last batch repeats; in follow
// tests, set cancel; once batches are exhausted it cancels the context
// (ending the loop) and stops feeding.
type fakeLoki struct {
	batches [][]loki.Entry
	calls   int
	gotOpts []loki.QueryOptions
	err     error
	cancel  context.CancelFunc
}

func (f *fakeLoki) QueryRange(_ context.Context, opts loki.QueryOptions) ([]loki.Entry, error) {
	f.gotOpts = append(f.gotOpts, opts)
	if f.err != nil {
		return nil, f.err
	}
	i := f.calls
	f.calls++
	if i >= len(f.batches) {
		if f.cancel != nil {
			f.cancel()
		}
		if len(f.batches) == 0 {
			return nil, nil
		}
		if f.cancel != nil {
			return nil, nil // follow: stop feeding once exhausted
		}
		return f.batches[len(f.batches)-1], nil
	}
	return f.batches[i], nil
}

type storedLoki struct{ entries []loki.Entry }

func (s storedLoki) QueryRange(_ context.Context, opts loki.QueryOptions) ([]loki.Entry, error) {
	var found []loki.Entry
	for _, e := range s.entries {
		if !e.TS.Before(opts.Start) {
			found = append(found, e)
		}
	}
	return found, nil
}

func entry(ns int64, proc, inst, line string) loki.Entry {
	return loki.Entry{TS: time.Unix(0, ns).UTC(), Proc: proc, Instance: inst, Line: line}
}

func runLogsCmd(t *testing.T, args []string, baseURL string, git *fakeGit, lk loki.Querier) appsResult {
	t.Helper()
	cmd := newLogsCmdWith(
		func(tok string) *api.Client { return api.NewClient(tok, api.WithBaseURL(baseURL)) },
		git,
		func(string) loki.Querier { return lk },
	)
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(context.Background())
	r := appsResult{stdout: outBuf.String(), stderr: errBuf.String(), err: err}
	var ee *exit.Error
	if errors.As(err, &ee) {
		r.exitCode = ee.Code
	}
	return r
}

// appOnlyServer serves just the app list (logs needs no ssh-keys).
func appOnlyServer(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apps":
			_, _ = w.Write([]byte(`[{"uuid":"u-1","name":"my-app","state":"running","miget":{"uuid":"m","name":"cmpeqe"},"region":{"id":1,"code":"eu-east-1"}}]`))
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}
}

func TestLogsOneShotRendersLines(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(appOnlyServer(t))
	defer srv.Close()

	lk := &fakeLoki{batches: [][]loki.Entry{{
		entry(100, "web", "tgwdl", "started"),
		entry(200, "worker", "q4m2", "job done"),
	}}}
	r := runLogsCmd(t, []string{"my-app"}, srv.URL, newFakeGit(), lk)
	if r.err != nil {
		t.Fatalf("logs: %v", r.err)
	}
	if !strings.Contains(r.stdout, "web.tgwdl: started\n") || !strings.Contains(r.stdout, "worker.q4m2: job done\n") {
		t.Errorf("unexpected stdout:\n%s", r.stdout)
	}
	// Selector built from the resolved app name, all processes.
	if got := lk.gotOpts[0].Selector; got != `{service_name=~"my-app-.+"}` {
		t.Errorf("selector = %q", got)
	}
	if lk.gotOpts[0].WorkspaceID != testWorkspace {
		t.Errorf("logs query workspace = %q, want the bound %s", lk.gotOpts[0].WorkspaceID, testWorkspace)
	}
	if lk.gotOpts[0].AppName != "my-app" || lk.gotOpts[0].Direction != "backward" {
		t.Errorf("opts = %+v", lk.gotOpts[0])
	}
}

const offAppsJSON = `[{"uuid":"u-1","name":"my-app","state":"running","log_storage":"off","region":{"id":1,"code":"eu-east-1"}}]`

func TestLogsSayWhenTheyAreNotStored(t *testing.T) {
	for _, args := range [][]string{{"my-app"}, {"my-app", "--follow"}} {
		withTempHome(t)
		stashCreds(t, "lyngbak_live_OK")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(offAppsJSON))
		}))
		lk := &fakeLoki{batches: [][]loki.Entry{{entry(100, "web", "tgwdl", "old")}}}
		r := runLogsCmd(t, args, srv.URL, newFakeGit(), lk)
		srv.Close()
		if r.err != nil || r.stdout != "" || !strings.Contains(r.stderr, `Logs of "my-app" are not stored`) {
			t.Errorf("%v: err = %v stdout = %q stderr = %q", args, r.err, r.stdout, r.stderr)
		}
	}
}

func TestLogsFollowEndsWhenStorageIsTurnedOff(t *testing.T) {
	storageCheckInterval = 0
	t.Cleanup(func() { storageCheckInterval = 30 * time.Second })
	var asked int
	state := "on"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		if r.URL.Path != "/apps/u-1" {
			t.Errorf("request to %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"uuid":"u-1","name":"my-app","log_storage":"` + state + `"}`))
		state = "off"
	}))
	defer srv.Close()
	lk := storedLoki{[]loki.Entry{entry(100, "web", "x", "a")}}
	watch := &storageWatch{Querier: lk, client: api.NewClient("tok", api.WithBaseURL(srv.URL)), appUUID: "u-1"}
	var out bytes.Buffer
	err := followLoop(context.Background(), watch, loki.QueryOptions{AppName: "my-app"}, time.Millisecond, time.Time{}, map[string]bool{}, false, &out)
	if !errors.Is(err, errLogsNotStored) || out.String() != "web.x: a\n" || asked != 2 {
		t.Errorf("err = %v out = %q asked = %d", err, out.String(), asked)
	}

	storageCheckInterval = time.Hour
	watch.off, watch.checked, asked = false, time.Now(), 0
	if _, err := watch.QueryRange(context.Background(), loki.QueryOptions{}); err != nil || asked != 0 {
		t.Errorf("asked %d times within the interval, err = %v", asked, err)
	}
	watch.off, storageCheckInterval, watch.checked = false, 0, time.Time{}
	srv.Close()
	if _, err := watch.QueryRange(context.Background(), loki.QueryOptions{}); err != nil {
		t.Errorf("a failed check ended the live view: %v", err)
	}
}

func TestLogsTimestampsFlag(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(appOnlyServer(t))
	defer srv.Close()

	lk := &fakeLoki{batches: [][]loki.Entry{{entry(0, "web", "tgwdl", "hi")}}}
	r := runLogsCmd(t, []string{"my-app", "-t"}, srv.URL, newFakeGit(), lk)
	if r.err != nil {
		t.Fatalf("logs: %v", r.err)
	}
	if !strings.Contains(r.stdout, "1970-01-01T00:00:00Z web.tgwdl: hi") {
		t.Errorf("expected timestamp prefix, got:\n%s", r.stdout)
	}
}

func TestLogsProcessFilterNarrowsSelector(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(appOnlyServer(t))
	defer srv.Close()

	lk := &fakeLoki{batches: [][]loki.Entry{{entry(1, "web", "x", "l")}}}
	r := runLogsCmd(t, []string{"my-app", "--process", "web"}, srv.URL, newFakeGit(), lk)
	if r.err != nil {
		t.Fatalf("logs: %v", r.err)
	}
	if got := lk.gotOpts[0].Selector; got != `{service_name="my-app-web"}` {
		t.Errorf("selector = %q, want exact web", got)
	}
}

func TestLogsEmptyResultNotesAndExitsZero(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(appOnlyServer(t))
	defer srv.Close()

	lk := &fakeLoki{batches: [][]loki.Entry{nil}}
	r := runLogsCmd(t, []string{"my-app"}, srv.URL, newFakeGit(), lk)
	if r.err != nil {
		t.Fatalf("logs: %v", r.err)
	}
	if r.stdout != "" {
		t.Errorf("stdout should be empty, got %q", r.stdout)
	}
	if !strings.Contains(r.stderr, "No logs for \"my-app\"") {
		t.Errorf("expected idle note on stderr, got %q", r.stderr)
	}
}

func TestLogsInvalidSinceFailsFast(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	// No server needed; parse should fail before any API call.
	lk := &fakeLoki{}
	r := runLogsCmd(t, []string{"my-app", "--since", "yesterday"}, "http://invalid.example", newFakeGit(), lk)
	if r.exitCode != exit.CodeUsage {
		t.Errorf("code = %d, want CodeUsage", r.exitCode)
	}
	if lk.calls != 0 {
		t.Errorf("Loki should not be queried on bad --since")
	}
}

func TestLogsRejectsUnsafeProcess(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	// A quote in --process would break/inject the LogQL selector; reject
	// it fail-fast, before any network call.
	lk := &fakeLoki{}
	r := runLogsCmd(t, []string{"my-app", "--process", `web"} |`}, "http://invalid.example", newFakeGit(), lk)
	if r.exitCode != exit.CodeUsage {
		t.Errorf("code = %d, want CodeUsage for unsafe --process", r.exitCode)
	}
	if lk.calls != 0 {
		t.Errorf("Loki must not be queried for an invalid --process")
	}
}

func TestLogsAppNotFound(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"uuid":"u-1","name":"other"}]`))
	}))
	defer srv.Close()
	r := runLogsCmd(t, []string{"my-app"}, srv.URL, newFakeGit(), &fakeLoki{})
	if r.exitCode != exit.CodeNotFound {
		t.Errorf("code = %d, want CodeNotFound", r.exitCode)
	}
}

func TestLogsNoCredentialsIsAuthRequired(t *testing.T) {
	withTempHome(t)
	r := runLogsCmd(t, []string{"my-app"}, "http://invalid.example", newFakeGit(), &fakeLoki{})
	if r.exitCode != exit.CodeAuthRequired {
		t.Errorf("code = %d, want CodeAuthRequired", r.exitCode)
	}
}

func TestLogsTokenHygiene(t *testing.T) {
	const fakeToken = "lyngbak_live_LOGSHYGIENE_NEVER_LEAK"
	withTempHome(t)
	stashCreds(t, fakeToken)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
	}))
	defer srv.Close()
	r := runLogsCmd(t, []string{"my-app"}, srv.URL, newFakeGit(), &fakeLoki{})
	if r.err == nil {
		t.Fatalf("expected error")
	}
	if strings.Contains(r.err.Error(), fakeToken) || strings.Contains(r.stdout, fakeToken) || strings.Contains(r.stderr, fakeToken) {
		t.Errorf("token leaked")
	}
}

func TestFollowLoopNoDupAcrossBoundary(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	lk := &fakeLoki{
		cancel: cancel,
		batches: [][]loki.Entry{
			{entry(100, "web", "x", "a"), entry(200, "web", "x", "b")}, // poll 1: a@100, b@200
			{entry(200, "web", "x", "b"), entry(300, "web", "x", "c")}, // poll 2: b@200 (dup), c@300
		},
	}
	var out bytes.Buffer
	base := loki.QueryOptions{Selector: `{service_name=~"my-app-.+"}`, AppName: "my-app"}
	err := followLoop(ctx, lk, base, time.Millisecond, time.Time{}, map[string]bool{}, false, &out)
	if err != nil {
		t.Fatalf("followLoop = %v, want nil on cancel", err)
	}
	want := "web.x: a\nweb.x: b\nweb.x: c\n" // b printed once, not twice
	if out.String() != want {
		t.Errorf("output:\n%q\nwant:\n%q", out.String(), want)
	}
	// Each poll advances Start to the last-seen timestamp and goes forward.
	if len(lk.gotOpts) >= 2 {
		if lk.gotOpts[1].Direction != "forward" || !lk.gotOpts[1].Start.Equal(time.Unix(0, 200).UTC()) {
			t.Errorf("poll 2 opts = %+v (want forward from ts=200)", lk.gotOpts[1])
		}
	}
}

func TestFollowLoopErrorPropagates(t *testing.T) {
	lk := &fakeLoki{err: exit.New(exit.CodeNetwork, "could not reach lyngbak logs API")}
	var out bytes.Buffer
	base := loki.QueryOptions{Selector: "x", AppName: "my-app"}
	err := followLoop(context.Background(), lk, base, time.Millisecond, time.Time{}, map[string]bool{}, false, &out)
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeNetwork {
		t.Errorf("followLoop error = %v, want CodeNetwork", err)
	}
}

func TestWatermark(t *testing.T) {
	fallback := time.Unix(0, 999).UTC()
	// empty → fallback + empty set
	if ts, seen := watermark(nil, fallback); !ts.Equal(fallback) || len(seen) != 0 {
		t.Errorf("watermark(nil) = %v, %v", ts, seen)
	}
	// max ts + identities at that ts (two lines share ts=200)
	es := []loki.Entry{
		entry(100, "web", "x", "a"),
		entry(200, "web", "x", "b"),
		entry(200, "web", "x", "c"),
	}
	ts, seen := watermark(es, fallback)
	if !ts.Equal(time.Unix(0, 200).UTC()) {
		t.Errorf("watermark ts = %v, want 200", ts)
	}
	if !seen[identity(es[1])] || !seen[identity(es[2])] || seen[identity(es[0])] {
		t.Errorf("seen set wrong: %v", seen)
	}
}

func TestParseSince(t *testing.T) {
	now := time.Unix(1_000_000, 0).UTC()
	if got, _ := parseSince("", now); !got.Equal(now.Add(-defaultLookback)) {
		t.Errorf("empty since = %v", got)
	}
	if got, _ := parseSince("1h", now); !got.Equal(now.Add(-time.Hour)) {
		t.Errorf("1h since = %v", got)
	}
	if got, err := parseSince("2026-06-01T00:00:00Z", now); err != nil || got.Year() != 2026 {
		t.Errorf("rfc3339 since = %v, %v", got, err)
	}
	if _, err := parseSince("nonsense", now); err == nil {
		t.Errorf("expected error on bad since")
	}
}

func TestLogsFollowSaysWhenStorageIsTurnedOff(t *testing.T) {
	withTempHome(t)
	stashCreds(t, "lyngbak_live_OK")
	storageCheckInterval = 0
	t.Cleanup(func() { storageCheckInterval = 30 * time.Second })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/apps/u-1" {
			_, _ = w.Write([]byte(`{"uuid":"u-1","name":"my-app","log_storage":"off"}`))
			return
		}
		_, _ = w.Write([]byte(strings.Replace(offAppsJSON, `"off"`, `"on"`, 1)))
	}))
	defer srv.Close()
	r := runLogsCmd(t, []string{"my-app", "--follow"}, srv.URL, newFakeGit(), storedLoki{[]loki.Entry{entry(time.Now().UnixNano(), "web", "x", "a")}})
	if r.err != nil || strings.Count(r.stdout, "web.x: a") != 1 || !strings.Contains(r.stderr, `Logs of "my-app" are not stored`) {
		t.Errorf("err = %v stderr = %q", r.err, r.stderr)
	}
}
