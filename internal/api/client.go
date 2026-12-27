// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

// Package api is the typed Lyngbak HTTP client. Each public method on
// Client wraps one endpoint and returns a typed result; errors are wrapped
// in *exit.Error and carry one of the categories ("request timed out",
// "lyngbak API rejected the request", "could not reach lyngbak API",
// "lyngbak API returned an invalid response") so a human can tell them apart.
package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const ProductionBaseURL = "https://app.lyngbak.com/api/v1"

// DefaultBaseURL is a var so a test build can target another Lyngbak
// environment with -ldflags "-X .../internal/api.DefaultBaseURL=<url>".
// Such a build keeps its own credentials file (see credentials.Path).
var DefaultBaseURL = ProductionBaseURL

const DefaultTimeout = 30 * time.Second

func DashboardURL(path string) string {
	return strings.TrimSuffix(strings.TrimSuffix(DefaultBaseURL, "/"), "/api/v1") + path
}

// Client is the Lyngbak API client. Construct via NewClient.
type Client struct {
	token        string
	baseURL      string
	http         *http.Client
	workspace    string
	stallTimeout time.Duration
}

// Option configures a Client at construction time.
type Option func(*Client)

// WithBaseURL overrides the base URL (used by httptest in tests).
func WithBaseURL(u string) Option {
	return func(c *Client) { c.baseURL = u }
}

// WithHTTPClient replaces the default *http.Client.
func WithHTTPClient(h *http.Client) Option {
	return func(c *Client) { c.http = h }
}

// WithWorkspace sets the workspace sent as X-Workspace-Id on every
// workspace-scoped request (see SetWorkspace).
func WithWorkspace(id string) Option {
	return func(c *Client) { c.workspace = id }
}

// SetWorkspace sets the workspace sent as X-Workspace-Id on every request
// except user-level ones. A request that sets the header itself keeps its
// own value.
func (c *Client) SetWorkspace(id string) { c.workspace = id }

// Workspace returns the client's default workspace ("" when none).
func (c *Client) Workspace() string { return c.workspace }

// UserLevelPath reports the endpoints that take no workspace. A workspace
// token answers 403 to a header naming another workspace, so a stale pin
// must not reach these (login and whoami run through them). /workspaces
// matches only itself: a future /workspaces/{id}/… route is
// workspace-scoped. /plans is not listed: the server adds the custom plans
// assigned to the workspace named by the header.
func UserLevelPath(path string) bool {
	path, _, _ = strings.Cut(path, "?")
	if path == "/workspaces" {
		return true
	}
	for _, p := range []string{"/users/me", "/regions", "/cli_sessions"} {
		if path == p || strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	return false
}

// NewClient builds a Client authenticated with the given bearer token.
func NewClient(token string, opts ...Option) *Client {
	c := &Client{
		token:        token,
		baseURL:      DefaultBaseURL,
		stallTimeout: DefaultStallTimeout,
		http: &http.Client{
			Timeout: DefaultTimeout,
			// Refuse redirects. The Lyngbak API never legitimately
			// redirects on documented endpoints, and refusing means a
			// misconfigured proxy can't forward our bearer token even
			// on same-host hops (where Go's default would preserve the
			// Authorization header).
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return errors.New("redirects refused")
			},
		},
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// workspaceNotFoundMsg is the API's answer to an X-Workspace-Id the token
// can't act in.
const workspaceNotFoundMsg = "Workspace not found or access denied"

// WorkspaceInaccessibleError is a 404 because the token can't act in the
// workspace named by X-Workspace-Id, as opposed to a missing resource.
type WorkspaceInaccessibleError struct {
	Workspace string
}

func (e *WorkspaceInaccessibleError) Error() string {
	return "workspace " + e.Workspace + " is not accessible with this token; pin another with: lyngbak workspace use <UUID>"
}

// workspaceHeader returns the X-Workspace-Id header map when id is
// non-empty. Used by methods that need to target a specific workspace
// instead of the user's default.
func workspaceHeader(id string) map[string]string {
	if id == "" {
		return nil
	}
	return map[string]string{"X-Workspace-Id": id}
}

type request struct {
	method  string
	path    string
	in      any // optional request body; encoded as JSON when non-nil
	out     any // optional response target; decoded from JSON when non-nil
	headers map[string]string
	once    bool // a POST whose answer is never stored, so it cannot be asked for again
}

// do performs an authenticated request and decodes a JSON response. It
// is the single place network-error classification, error wrapping,
// and exit-code mapping happen.
func (c *Client) do(ctx context.Context, r request) error {
	endpoint := strings.TrimRight(c.baseURL, "/") + r.path

	var payload []byte
	if r.in != nil {
		b, err := json.Marshal(r.in)
		if err != nil {
			return exit.Wrap(exit.CodeGeneral, fmt.Errorf("encode request body: %w", err))
		}
		payload = b
	}
	// The API replays the first answer to a POST sent again with the same
	// key, so a POST whose answer was lost can be sent again safely.
	key := ""
	if r.method == http.MethodPost && !r.once && r.headers[IdempotencyHeader] == "" {
		key = newIdempotencyKey()
	}

	resp, req, err := c.exchange(ctx, r, endpoint, payload, key)
	if err != nil && key != "" && ctx.Err() == nil {
		resp, req, err = c.resend(ctx, r, endpoint, payload, key, err)
	}
	if err != nil && r.once && unanswered(err) {
		err = exit.Wrap(exitCode(err), fmt.Errorf("%w; %s", err, maybeDone))
	}
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return statusError(resp, req)
	}
	if r.out == nil {
		return nil
	}
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return readBodyError(ctx, err, c.http.Timeout)
	}
	if len(respBody) == 0 {
		return nil
	}
	if err := json.Unmarshal(respBody, r.out); err != nil {
		return exit.Wrap(exit.CodeGeneral, fmt.Errorf("lyngbak API returned an invalid response: decode body: %w", err))
	}
	return nil
}

var (
	resendInterval = 2 * time.Second
	resendWindow   = 2 * time.Minute
)

const stillRunningMsg = "A request with this Idempotency-Key is still running"

const maybeDone = "it may still have gone through, so check before running this again"

func (c *Client) exchange(ctx context.Context, r request, endpoint string, payload []byte, key string) (*http.Response, *http.Request, error) {
	req, err := c.newRequest(ctx, r, endpoint, payload, key)
	if err != nil {
		return nil, nil, exit.Wrap(exit.CodeGeneral, fmt.Errorf("build request: %w", err))
	}
	resp, err := c.http.Do(req)
	if err != nil {
		failed := classifyTransportError(ctx, err, c.http.Timeout)
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "dial" {
			return nil, req, failed
		}
		return nil, req, &unansweredError{failed}
	}
	if key == "" {
		return resp, req, nil
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, req, &unansweredError{readBodyError(ctx, err, c.http.Timeout)}
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return resp, req, nil
}

type unansweredError struct{ error }

func (e *unansweredError) Unwrap() error { return e.error }

func unanswered(err error) bool {
	var ue *unansweredError
	return errors.As(err, &ue)
}

func (c *Client) resend(ctx context.Context, r request, endpoint string, payload []byte, key string, first error) (*http.Response, *http.Request, error) {
	deadline := time.Now().Add(resendWindow)
	for {
		resp, req, err := c.exchange(ctx, r, endpoint, payload, key)
		if err != nil {
			if ctx.Err() == nil && (unanswered(first) || unanswered(err)) {
				err = exit.Wrap(exitCode(err), fmt.Errorf("%w; %s", err, maybeDone))
			}
			return nil, req, err
		}
		if !stillRunning(resp) {
			return resp, req, nil
		}
		if time.Now().After(deadline) {
			return nil, req, exit.New(exit.CodeNetwork, "Lyngbak is still working on this request; "+maybeDone)
		}
		select {
		case <-ctx.Done():
			return nil, req, classifyTransportError(ctx, ctx.Err(), 0)
		case <-time.After(resendInterval):
		}
	}
}

func stillRunning(resp *http.Response) bool {
	if resp.StatusCode != http.StatusConflict {
		return false
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body = io.NopCloser(bytes.NewReader(body))
	return strings.HasPrefix(parseAPIError(bytes.NewReader(body)), stillRunningMsg)
}

func exitCode(err error) int {
	var ee *exit.Error
	if errors.As(err, &ee) {
		return ee.Code
	}
	return exit.CodeGeneral
}

// IdempotencyHeader names the key the API dedupes a POST by.
const IdempotencyHeader = "Idempotency-Key"

func newIdempotencyKey() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (c *Client) newRequest(ctx context.Context, r request, endpoint string, payload []byte, key string) (*http.Request, error) {
	var body io.Reader
	if payload != nil {
		body = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, r.method, endpoint, body)
	if err != nil {
		return nil, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Accept", "application/json")
	if r.in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range r.headers {
		req.Header.Set(k, v)
	}
	if c.workspace != "" && req.Header.Get("X-Workspace-Id") == "" && !UserLevelPath(r.path) {
		req.Header.Set("X-Workspace-Id", c.workspace)
	}
	if key != "" {
		req.Header.Set(IdempotencyHeader, key)
	}
	return req, nil
}

// APIError is a non-2xx answer from the API: its HTTP status and the
// server's message. The exit code wraps it, so callers branch on the status
// with StatusCode instead of matching the text.
type APIError struct {
	StatusCode  int
	Message     string
	CheckoutURL string
	ApprovalID  string
	Status      string
	RetryAfter  time.Duration
	text        string
}

func (e *APIError) Error() string { return e.text }

// StatusCode returns the HTTP status of the API rejection in err's chain,
// or 0 when err is not one (a transport or local failure).
func StatusCode(err error) int {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.StatusCode
	}
	return 0
}

func CheckoutURL(err error) string {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae.CheckoutURL
	}
	return ""
}

// statusError maps a non-2xx response to its exit code and reads the API's
// message from the body. The caller closes the body.
func statusError(resp *http.Response, req *http.Request) error {
	body, _ := io.ReadAll(resp.Body)
	apiMsg := parseAPIError(bytes.NewReader(body))
	checkout := checkoutURLIn(body)
	approval := approvalIDIn(body)
	if approval != "" {
		apiMsg += "; follow it with: lyngbak approvals get " + approval
	}
	rejected := func(code int, text string) error {
		return exit.Wrap(code, &APIError{
			StatusCode:  resp.StatusCode,
			Message:     apiMsg,
			CheckoutURL: checkout,
			ApprovalID:  approval,
			Status:      statusIn(body),
			RetryAfter:  retryAfter(resp.Header.Get("Retry-After")),
			text:        text,
		})
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return rejected(exit.CodeAuthRequired, "lyngbak API rejected the request: "+apiMsg)
	case http.StatusForbidden:
		if strings.HasPrefix(apiMsg, ungrantedWorkspacePrefix) {
			apiMsg += " Or run `lyngbak login` again and choose this workspace."
		}
		return rejected(exit.CodePermissionDenied, "lyngbak API rejected the request: "+apiMsg)
	case http.StatusNotFound:
		if ws := req.Header.Get("X-Workspace-Id"); ws != "" && apiMsg == workspaceNotFoundMsg {
			return exit.Wrap(exit.CodeNotFound, &WorkspaceInaccessibleError{Workspace: ws})
		}
		return rejected(exit.CodeNotFound, "lyngbak API rejected the request: "+apiMsg)
	default:
		return rejected(exit.CodeNetwork, fmt.Sprintf("lyngbak API rejected the request: %s (status %d)", apiMsg, resp.StatusCode))
	}
}

// readBodyError classifies a failed read of a 2xx body. The client timeout
// and the caller's context also cover the body read; those are timeouts or
// cancellations, not a bad response.
func readBodyError(ctx context.Context, err error, clientTimeout time.Duration) error {
	var ne interface{ Timeout() bool }
	if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()) {
		return classifyTransportError(ctx, err, clientTimeout)
	}
	return exit.Wrap(exit.CodeGeneral, fmt.Errorf("lyngbak API returned an invalid response: read body: %w", err))
}

// classifyTransportError maps net/http transport errors into the three
// categories: timeout, cancelled, and pre-network "could not reach"
// (DNS / connection refused / TLS). A timeout names the client's own limit
// only when that limit tripped; a deadline set by the caller's context
// keeps the generic wording, since the client didn't choose it.
func classifyTransportError(ctx context.Context, err error, clientTimeout time.Duration) error {
	switch ctx.Err() {
	case context.DeadlineExceeded:
		return exit.New(exit.CodeNetwork, "request timed out: deadline exceeded")
	case context.Canceled:
		return exit.New(exit.CodeCancelled, "request cancelled")
	}
	var ue *url.Error
	timedOut := errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ue) && ue.Timeout())
	if timedOut {
		if clientTimeout > 0 {
			return exit.New(exit.CodeNetwork, fmt.Sprintf("request timed out after %s", clientTimeout))
		}
		return exit.New(exit.CodeNetwork, "request timed out: deadline exceeded")
	}
	if errors.Is(err, context.Canceled) {
		return exit.New(exit.CodeCancelled, "request cancelled")
	}
	if ue != nil {
		return exit.Wrap(exit.CodeNetwork, fmt.Errorf("could not reach lyngbak API: %w", ue.Err))
	}
	return exit.Wrap(exit.CodeNetwork, fmt.Errorf("could not reach lyngbak API: %w", err))
}

// parseAPIError extracts the human message from an error body: the first
// non-empty of "error", "message" and "errors", each a string, a list or a
// map of field to message(s) (see errorText). A "checkout_url" (payment
// required) is appended as a checkout hint. A body that is not JSON, or
// carries none of these, falls back to the trimmed body. A bare "Unit" is
// reported as a refusal without a reason.
func parseAPIError(body io.Reader) string {
	msg := apiErrorText(body)
	if msg == emptyFailure {
		return "the server refused without giving a reason"
	}
	return msg
}

// emptyFailure is what the API renders for a dry-monads Failure() with no
// value.
const emptyFailure = "Unit"

func apiErrorText(body io.Reader) string {
	data, err := io.ReadAll(body)
	if err != nil || len(data) == 0 {
		return "no body"
	}
	var parsed struct {
		Error       json.RawMessage `json:"error"`
		Message     json.RawMessage `json:"message"`
		Errors      json.RawMessage `json:"errors"`
		Details     json.RawMessage `json:"details"`
		CheckoutURL string          `json:"checkout_url"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return strings.TrimSpace(string(data))
	}
	msg := ""
	for _, raw := range []json.RawMessage{parsed.Error, parsed.Message, parsed.Errors} {
		if msg = errorText(raw); msg != "" {
			break
		}
	}
	if msg == "" && parsed.CheckoutURL == "" {
		return strings.TrimSpace(string(data))
	}
	if d := detailsText(parsed.Details); d != "" && msg != "" && !strings.Contains(msg, d) {
		msg += "; " + d
	}
	if u := strings.TrimSpace(parsed.CheckoutURL); u != "" && !strings.Contains(msg, u) {
		if msg == "" {
			msg = "payment required"
		}
		msg += "; complete checkout at " + u + ", then re-run the command"
	}
	return msg
}

// ungrantedWorkspacePrefix opens the API's answer to a personal token used
// in a workspace it was not given at login.
const ungrantedWorkspacePrefix = "This token may not act in this workspace."

// approvalIDIn reads the approval a 402 asked for, or the one a 409 says
// already bought the purchase.
func approvalIDIn(body []byte) string {
	var parsed struct {
		ApprovalID string `json:"approval_id"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		return ""
	}
	return strings.TrimSpace(parsed.ApprovalID)
}

func statusIn(body []byte) string {
	var parsed struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		return ""
	}
	return strings.TrimSpace(parsed.Status)
}

func retryAfter(header string) time.Duration {
	seconds, err := strconv.Atoi(strings.TrimSpace(header))
	if err != nil || seconds <= 0 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

func checkoutURLIn(body []byte) string {
	var parsed struct {
		CheckoutURL string `json:"checkout_url"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		return ""
	}
	return strings.TrimSpace(parsed.CheckoutURL)
}

const maxDetailsRunes = 300

func detailsText(raw json.RawMessage) string {
	var fields map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &fields) != nil {
		return ""
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		var list []string
		if json.Unmarshal(fields[k], &list) != nil {
			var one string
			if json.Unmarshal(fields[k], &one) != nil {
				continue
			}
			list = []string{one}
		}
		var msgs []string
		for _, m := range list {
			if m = strings.TrimSpace(m); m != "" {
				msgs = append(msgs, m)
			}
		}
		switch {
		case len(msgs) == 0:
		case k == "base":
			parts = append(parts, strings.Join(msgs, ", "))
		default:
			parts = append(parts, k+": "+strings.Join(msgs, ", "))
		}
	}
	text := []rune(strings.Join(parts, "; "))
	if len(text) > maxDetailsRunes {
		return string(text[:maxDetailsRunes-1]) + "…"
	}
	return string(text)
}

// errorText flattens the shapes the API uses for an error value: a string,
// a list of strings, or a map of field to message(s) (ActiveModel errors),
// rendered as "field message" in key order.
func errorText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		var parts []string
		for _, item := range list {
			if t := errorText(item); t != "" {
				parts = append(parts, t)
			}
		}
		return strings.Join(parts, "; ")
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) == nil {
		keys := make([]string, 0, len(fields))
		for k := range fields {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var parts []string
		for _, k := range keys {
			t := errorText(fields[k])
			if t == "" {
				continue
			}
			if k == "base" {
				parts = append(parts, t)
			} else {
				parts = append(parts, k+" "+t)
			}
		}
		return strings.Join(parts, "; ")
	}
	return ""
}
