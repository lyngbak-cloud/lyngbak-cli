// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/target"
)

const (
	browserToken      = "lyngbak_live_BROWSER0123456789abcdef0123456789"
	browserPollSecret = "pollsecret_9f8e7d6c5b4a"
	browserCode       = "WXYZ-2468"
	browserURL        = "https://app.lyngbak.com/cli/login/0b7c1d2e-0000-7000-8000-000000000001"
	sessionExpiry     = "2026-12-07T12:10:00Z"
	tokenExpiry       = "2027-03-07T12:00:00Z"
)

type pollAnswer struct {
	status     int
	retryAfter string
	body       string
}

var (
	answerPending  = pollAnswer{status: http.StatusAccepted, body: `{"status":"pending"}`}
	answerApproved = pollAnswer{status: http.StatusOK, body: `{"status":"approved","token":"` + browserToken + `","expires_at":"` + tokenExpiry + `"}`}
)

type loginServer struct {
	*httptest.Server
	mu          sync.Mutex
	answers     []pollAnswer
	polls       int
	started     int
	deviceName  string
	authHeaders []string

	workspaces   string
	revokeStatus int
	revoked      []string
}

func newLoginServer(t *testing.T, answers ...pollAnswer) *loginServer {
	t.Helper()
	s := &loginServer{answers: answers}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		switch r.URL.Path {
		case "/cli_sessions":
			s.started++
			s.authHeaders = append(s.authHeaders, r.Header.Get("Authorization"))
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			s.deviceName = body["device_name"]
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"0b7c1d2e-0000-7000-8000-000000000001","poll_secret":"` + browserPollSecret + `","user_code":"` + browserCode + `","verification_url":"` + browserURL + `","expires_at":"` + sessionExpiry + `","interval":5}`))
		case "/cli_sessions/0b7c1d2e-0000-7000-8000-000000000001/token":
			s.authHeaders = append(s.authHeaders, r.Header.Get("Authorization"))
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["poll_secret"] != browserPollSecret {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":"Not found"}`))
				return
			}
			if s.polls >= len(s.answers) {
				t.Errorf("unexpected poll %d", s.polls+1)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			a := s.answers[s.polls]
			s.polls++
			if a.retryAfter != "" {
				w.Header().Set("Retry-After", a.retryAfter)
			}
			w.WriteHeader(a.status)
			_, _ = w.Write([]byte(a.body))
		case "/users/me":
			if r.Header.Get("Authorization") != "Bearer "+browserToken {
				t.Errorf("/users/me Authorization = %q", r.Header.Get("Authorization"))
			}
			_, _ = w.Write([]byte(`{"email":"dev@example.com","name":"Dev","id":"u_1"}`))
		case "/users/me/api_token":
			s.revoked = append(s.revoked, r.Method+" "+strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
			w.WriteHeader(s.revokeStatus)
		case "/workspaces":
			if s.workspaces != "" {
				_, _ = w.Write([]byte(s.workspaces))
				return
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"Not Found"}`))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

type browserSeams struct {
	sleeps []time.Duration
	now    time.Time
	*checkoutStubs
}

func stubBrowserLogin(t *testing.T, browser bool, openErr error) *browserSeams {
	t.Helper()
	s := &browserSeams{now: time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)}
	s.checkoutStubs = stubCheckout(t, true, browser, openErr)
	oldInteractive, oldSleep, oldNow, oldHost := loginInteractive, loginSleep, loginNow, hostname
	loginInteractive = func(io.Reader) bool { return true }
	loginSleep = func(ctx context.Context, d time.Duration) error {
		s.sleeps = append(s.sleeps, d)
		s.now = s.now.Add(d)
		return ctx.Err()
	}
	loginNow = func() time.Time { return s.now }
	hostname = func() (string, error) { return "laptop", nil }
	t.Cleanup(func() { loginInteractive, loginSleep, loginNow, hostname = oldInteractive, oldSleep, oldNow, oldHost })
	return s
}

func runBrowserLoginCmd(t *testing.T, ctx context.Context, args []string, baseURL string) loginResult {
	t.Helper()
	cmd := newLoginCmdWith(func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(baseURL))
	})
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs(args)
	err := cmd.ExecuteContext(ctx)
	r := loginResult{stdout: outBuf.String(), stderr: errBuf.String(), err: err}
	var ee *exit.Error
	if errors.As(err, &ee) {
		r.exitCode = ee.Code
	}
	return r
}

func assertNoSecretsShown(t *testing.T, r loginResult) {
	t.Helper()
	for _, secret := range []string{browserToken, browserPollSecret} {
		if strings.Contains(r.stdout, secret) || strings.Contains(r.stderr, secret) || (r.err != nil && strings.Contains(r.err.Error(), secret)) {
			t.Errorf("secret %q shown: stdout %q stderr %q err %v", secret, r.stdout, r.stderr, r.err)
		}
	}
}

func TestBrowserLoginApproved(t *testing.T) {
	withTempHome(t)
	seams := stubBrowserLogin(t, true, nil)
	srv := newLoginServer(t, answerPending, answerApproved)

	r := runBrowserLoginCmd(t, context.Background(), nil, srv.URL)
	if r.err != nil {
		t.Fatalf("login: %v (stderr %q)", r.err, r.stderr)
	}
	assertNoSecretsShown(t, r)
	for _, want := range []string{"Your one-time code: " + browserCode, "Opening " + browserURL + " in your browser", "Waiting for approval"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr missing %q: %q", want, r.stderr)
		}
	}
	if !strings.Contains(r.stdout, "Logged in as dev@example.com.") {
		t.Errorf("stdout = %q", r.stdout)
	}
	if len(seams.opened) != 1 || seams.opened[0] != browserURL {
		t.Errorf("opened %v", seams.opened)
	}
	if got := seams.sleeps; len(got) != 2 || got[0] != 5*time.Second || got[1] != 5*time.Second {
		t.Errorf("sleeps = %v, want two 5s waits", got)
	}
	if srv.deviceName != "laptop" {
		t.Errorf("device_name = %q", srv.deviceName)
	}
	for _, h := range srv.authHeaders {
		if h != "" {
			t.Errorf("session request carried Authorization %q", h)
		}
	}
	c, err := credentials.LoadFile()
	if err != nil {
		t.Fatal(err)
	}
	if c.AccessToken != browserToken || !c.IssuedByLogin || !c.ExpiresAt.Equal(time.Date(2027, 3, 7, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("saved = issued %v, expires %v, token matches %v", c.IssuedByLogin, c.ExpiresAt, c.AccessToken == browserToken)
	}
}

func TestBrowserLoginRevokesATokenItDoesNotSave(t *testing.T) {
	const workspaces = `[{"uuid":"11111111-1111-4111-8111-111111111111","name":"One"},{"uuid":"22222222-2222-4222-8222-222222222222","name":"Two"}]`
	for _, tc := range []struct {
		name         string
		args         []string
		pickErr      error
		revokeStatus int
		wantCode     int
		wantStderr   string
	}{
		{"picker cancelled", nil, exit.New(exit.CodeCancelled, "cancelled"), http.StatusNoContent, exit.CodeCancelled, "has been revoked"},
		{"unknown workspace", []string{"-w", "Three"}, nil, http.StatusNoContent, exit.CodeNotFound, "has been revoked"},
		{"revoke fails", nil, exit.New(exit.CodeCancelled, "cancelled"), http.StatusInternalServerError, exit.CodeCancelled, "could not be revoked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stubBrowserLogin(t, true, nil)
			oldInteractive, oldPicker := stdinInteractive, workspacePicker
			stdinInteractive = func() bool { return true }
			workspacePicker = func(string, []target.Choice) (string, error) { return "", tc.pickErr }
			t.Cleanup(func() { stdinInteractive, workspacePicker = oldInteractive, oldPicker })
			srv := newLoginServer(t, answerApproved)
			srv.workspaces, srv.revokeStatus = workspaces, tc.revokeStatus

			r := runBrowserLoginCmd(t, context.Background(), tc.args, srv.URL)
			if r.exitCode != tc.wantCode {
				t.Errorf("exit = %d (%v), want %d", r.exitCode, r.err, tc.wantCode)
			}
			if len(srv.revoked) != 1 || srv.revoked[0] != "DELETE "+browserToken {
				t.Errorf("revoke requests = %d, want one for the issued token", len(srv.revoked))
			}
			if !strings.Contains(r.stderr, tc.wantStderr) {
				t.Errorf("stderr = %q, want %q", r.stderr, tc.wantStderr)
			}
			assertNoSecretsShown(t, r)
			if _, err := credentials.LoadFile(); err == nil {
				t.Error("credentials stored")
			}
		})
	}
}

func TestBrowserLoginBacksOffWhenRateLimited(t *testing.T) {
	withTempHome(t)
	seams := stubBrowserLogin(t, true, nil)
	srv := newLoginServer(t,
		pollAnswer{status: http.StatusTooManyRequests, retryAfter: "12", body: `{"error":"Too many requests"}`},
		pollAnswer{status: http.StatusTooManyRequests, retryAfter: "1", body: `{"error":"Too many requests"}`},
		answerApproved,
	)

	r := runBrowserLoginCmd(t, context.Background(), nil, srv.URL)
	if r.err != nil {
		t.Fatalf("login: %v", r.err)
	}
	want := []time.Duration{5 * time.Second, 12 * time.Second, 5 * time.Second}
	if len(seams.sleeps) != len(want) {
		t.Fatalf("sleeps = %v, want %v", seams.sleeps, want)
	}
	for i := range want {
		if seams.sleeps[i] != want[i] {
			t.Errorf("sleeps = %v, want %v", seams.sleeps, want)
		}
	}
}

func TestBrowserLoginEndsWithoutAToken(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer pollAnswer
		want   string
	}{
		{"denied", pollAnswer{status: http.StatusGone, body: `{"status":"denied","error":"Login was denied"}`}, "denied in the browser"},
		{"expired", pollAnswer{status: http.StatusGone, body: `{"status":"expired","error":"Login expired"}`}, "expired before it was approved"},
		{"redeemed", pollAnswer{status: http.StatusGone, body: `{"status":"redeemed","error":"Already used"}`}, "already used"},
		{"unknown session", pollAnswer{status: http.StatusNotFound, body: `{"error":"Not found"}`}, "login session not found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stubBrowserLogin(t, true, nil)
			srv := newLoginServer(t, answerPending, tc.answer)

			r := runBrowserLoginCmd(t, context.Background(), nil, srv.URL)
			if r.exitCode != exit.CodeAuthRequired || !strings.Contains(r.err.Error(), tc.want) {
				t.Errorf("code = %d, err = %v; want %d and %q", r.exitCode, r.err, exit.CodeAuthRequired, tc.want)
			}
			assertNoSecretsShown(t, r)
			if _, err := credentials.LoadFile(); err == nil {
				t.Error("a credential was saved")
			}
		})
	}
}

func TestBrowserLoginStopsAtTheSessionExpiry(t *testing.T) {
	withTempHome(t)
	seams := stubBrowserLogin(t, true, nil)
	seams.now = time.Date(2026, 12, 7, 12, 9, 58, 0, time.UTC)
	srv := newLoginServer(t)

	r := runBrowserLoginCmd(t, context.Background(), nil, srv.URL)
	if r.exitCode != exit.CodeAuthRequired || !strings.Contains(r.err.Error(), "expired") {
		t.Errorf("code = %d, err = %v", r.exitCode, r.err)
	}
	if srv.polls != 0 {
		t.Errorf("polled %d times after the session expired", srv.polls)
	}
}

func TestBrowserLoginCancelled(t *testing.T) {
	withTempHome(t)
	stubBrowserLogin(t, true, nil)
	srv := newLoginServer(t, answerPending)
	ctx, cancel := context.WithCancel(context.Background())
	oldSleep := loginSleep
	calls := 0
	loginSleep = func(c context.Context, d time.Duration) error {
		calls++
		if calls == 2 {
			cancel()
		}
		return c.Err()
	}
	t.Cleanup(func() { loginSleep = oldSleep })

	r := runBrowserLoginCmd(t, ctx, nil, srv.URL)
	if r.exitCode != exit.CodeCancelled || !strings.Contains(r.err.Error(), "login cancelled") {
		t.Errorf("code = %d, err = %v", r.exitCode, r.err)
	}
	if _, err := credentials.LoadFile(); err == nil {
		t.Error("a credential was saved")
	}
}

func TestBrowserLoginPrintsTheURLWhenItCannotOpenOne(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		browser bool
		openErr error
		opens   int
	}{
		{"--no-browser", []string{"--no-browser"}, true, nil, 0},
		{"no browser available", nil, false, nil, 0},
		{"the opener fails", nil, true, errors.New("no opener"), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			seams := stubBrowserLogin(t, tc.browser, tc.openErr)
			srv := newLoginServer(t, answerApproved)

			r := runBrowserLoginCmd(t, context.Background(), tc.args, srv.URL)
			if r.err != nil {
				t.Fatalf("login: %v", r.err)
			}
			if !strings.Contains(r.stderr, "Open this URL on any device and check that it shows the same code: "+browserURL) {
				t.Errorf("stderr = %q", r.stderr)
			}
			if len(seams.opened) != tc.opens {
				t.Errorf("opened %v, want %d", seams.opened, tc.opens)
			}
		})
	}
}

func TestLoginPasteSkipsTheBrowser(t *testing.T) {
	withTempHome(t)
	stubBrowserLogin(t, true, nil)
	srv := usersMeServer(t, http.StatusOK, `{"email":"dev@example.com","name":"Dev","id":"u_1"}`)
	defer srv.Close()

	r := runLoginCmd(t, []string{"--paste"}, "lyngbak_live_PASTED\n", srv.URL)
	if r.err != nil {
		t.Fatalf("login --paste: %v", r.err)
	}
	c, err := credentials.LoadFile()
	if err != nil || c.AccessToken != "lyngbak_live_PASTED" || c.IssuedByLogin || !c.ExpiresAt.IsZero() {
		t.Errorf("saved = %+v, %v; want the pasted token, not marked as issued by login", c != nil && c.IssuedByLogin, err)
	}
}

func TestLoginEnvTokenSkipsTheBrowser(t *testing.T) {
	withTempHome(t)
	stubBrowserLogin(t, true, nil)
	srv := usersMeServer(t, http.StatusOK, `{"email":"dev@example.com","name":"Dev","id":"u_1"}`)
	defer srv.Close()
	t.Setenv(credentials.EnvToken, "lyngbak_live_ENVTOKEN")

	r := runLoginCmd(t, nil, "", srv.URL)
	if r.err != nil {
		t.Fatalf("login: %v", r.err)
	}
	if strings.Contains(r.stderr, "one-time code") {
		t.Errorf("browser flow ran with the env token set: %q", r.stderr)
	}
}

func TestDeviceName(t *testing.T) {
	old := hostname
	t.Cleanup(func() { hostname = old })
	for _, tc := range []struct {
		name string
		host string
		err  error
		want string
	}{
		{"hostname", "laptop.local", nil, "laptop.local"},
		{"error", "", errors.New("no hostname"), "unknown"},
		{"blank", "  ", nil, "unknown"},
		{"too long", strings.Repeat("h", 150), nil, strings.Repeat("h", 100)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hostname = func() (string, error) { return tc.host, tc.err }
			if got := deviceName(); got != tc.want {
				t.Errorf("deviceName() = %q, want %q", got, tc.want)
			}
		})
	}
}

type revokeServer struct {
	*httptest.Server
	mu      sync.Mutex
	revoked []string
}

func newRevokeServer(t *testing.T, status int) *revokeServer {
	t.Helper()
	s := &revokeServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/users/me/api_token" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		s.mu.Lock()
		s.revoked = append(s.revoked, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		s.mu.Unlock()
		w.WriteHeader(status)
		if status >= 300 {
			_, _ = w.Write([]byte(`{"error":"Something went wrong"}`))
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func runLogoutAgainst(t *testing.T, baseURL string) logoutResult {
	t.Helper()
	cmd := newLogoutCmdWith(func(tok string) *api.Client {
		return api.NewClient(tok, api.WithBaseURL(baseURL))
	})
	var outBuf, errBuf bytes.Buffer
	cmd.SetOut(&outBuf)
	cmd.SetErr(&errBuf)
	cmd.SetArgs(nil)
	err := cmd.ExecuteContext(context.Background())
	r := logoutResult{stdout: outBuf.String(), stderr: errBuf.String(), err: err}
	var ee *exit.Error
	if errors.As(err, &ee) {
		r.exitCode = ee.Code
	}
	return r
}

func saveIssuedToken(t *testing.T) {
	t.Helper()
	if err := credentials.Save(&credentials.Credentials{AccessToken: browserToken, IssuedByLogin: true, SavedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
}

func TestLogoutRevokesATokenIssuedByLogin(t *testing.T) {
	withTempHome(t)
	saveIssuedToken(t)
	srv := newRevokeServer(t, http.StatusNoContent)

	r := runLogoutAgainst(t, srv.URL)
	if r.err != nil {
		t.Fatalf("logout: %v", r.err)
	}
	if len(srv.revoked) != 1 || srv.revoked[0] != browserToken {
		t.Errorf("revoked %d tokens, want the stored one", len(srv.revoked))
	}
	if !strings.Contains(r.stdout, "Revoked the token on Lyngbak.") || !strings.Contains(r.stdout, "Logged out.") {
		t.Errorf("stdout = %q", r.stdout)
	}
	if strings.Contains(r.stdout+r.stderr, browserToken) {
		t.Error("token shown")
	}
	if _, err := credentials.LoadFile(); err == nil {
		t.Error("credentials still stored")
	}
}

func TestLogoutStillClearsWhenRevokeFails(t *testing.T) {
	withTempHome(t)
	saveIssuedToken(t)
	srv := newRevokeServer(t, http.StatusInternalServerError)

	r := runLogoutAgainst(t, srv.URL)
	if r.err != nil {
		t.Fatalf("logout: %v", r.err)
	}
	if !strings.Contains(r.stderr, "warning: could not revoke the token on Lyngbak") || strings.Contains(r.stderr, browserToken) {
		t.Errorf("stderr = %q", r.stderr)
	}
	if _, err := credentials.LoadFile(); err == nil {
		t.Error("credentials still stored")
	}
}

func TestLogoutLeavesOtherTokensAlone(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  string
	}{
		{"pasted token", ""},
		{"env token set beside a pasted one", "lyngbak_live_ENV"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withTempHome(t)
			stashCreds(t, "lyngbak_live_PASTED")
			t.Setenv(credentials.EnvToken, tc.env)
			srv := newRevokeServer(t, http.StatusNoContent)

			r := runLogoutAgainst(t, srv.URL)
			if r.err != nil {
				t.Fatalf("logout: %v", r.err)
			}
			if len(srv.revoked) != 0 {
				t.Errorf("revoked %d tokens, want none", len(srv.revoked))
			}
			if _, err := credentials.LoadFile(); err == nil {
				t.Error("credentials still stored")
			}
		})
	}
}
