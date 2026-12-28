// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

const logTestSent = `{"regions":["eu-east-1","us-east-1"],"sent_at":"2026-12-28T10:00:05Z"}`

const logFailingJSON = `"state":"failing","status":{"state":"failing","failing_since":"2026-12-28T09:00:00.000Z","last_delivery_at":"2026-12-28T08:59:00.000Z",` +
	`"last_error":{"class":"auth","status":401,"message":"no \u001b[31mentry\u001b[0m\nState: delivering\u009b2J\u202e","at":"2026-12-28T10:00:00.000Z"},` +
	`"backlog_bytes":3145728,"backlog_oldest_at":"2026-12-28T09:00:00.000Z","first_lines_expire_at":"2026-12-29T09:00:00.000Z","reported_at":"2026-12-28T10:01:00.000Z",` +
	`"last_24_hours":{"delivered":1200,"refused":3,"expired":4,"over_limit":5},"new_field":"kept","regions":[` +
	`{"region":"eu-east-1","state":"failing","failing_since":"2026-12-28T09:00:00.000Z","last_error":{"class":"auth","status":401,"message":"denied"}},` +
	`{"region":"us-east-1","state":"delivering"}]}`

func fastLogTest(t *testing.T) {
	t.Helper()
	delays, wait := logTestDelays, logTestWait
	t.Cleanup(func() { logTestDelays, logTestWait = delays, wait })
	logTestDelays, logTestWait = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}, 5*time.Second
}

func testResult(sentAt, state string, regions ...string) logPoll {
	return logPoll{fields: `"test":{"state":"` + state + `","sent_at":"` + sentAt + `","outdated":false,"regions":[` + strings.Join(regions, ",") + `]}`}
}

func TestLogTestWaitsForItsResult(t *testing.T) {
	const at = "2026-12-28T10:00:05.734Z"
	eu, us := `{"region":"eu-east-1","state":"delivered","error":null}`, `{"region":"us-east-1","state":"delivered","error":null}`
	pending := `{"region":"us-east-1","state":"pending","error":null}`
	refused := `{"region":"us-east-1","state":"failed","error":{"class":"auth","status":401,"message":"bad \u001b[2Jlogin"}}`
	silent := `{"region":"us-east-1","state":"failed","error":{"class":"no_answer","status":null,"message":"The region did not answer."}}`
	untried := `{"region":"us-east-1","state":"not_tried","error":{"class":"too_soon","status":null,"message":"the receiver was tested a moment ago"}}`
	noTest := logPoll{fields: `"test":null`}
	cases := []struct {
		name   string
		polls  []logPoll
		polled int
		code   int
		out    []string
		err    []string
		not    string
	}{
		{"arrived", []logPoll{testResult(at, "delivered", eu, us)}, 1, 0, []string{"eu-east-1: delivered", "us-east-1: delivered", "arrived"}, nil, ""},
		{"first an older result", []logPoll{noTest, testResult("2026-12-28T10:00:04.999Z", "failed", refused), testResult(at, "delivered", eu, us)}, 3, 0, []string{"eu-east-1: delivered"}, nil, "401"},
		{"one region failed", []logPoll{testResult(at, "failed", eu, refused)}, 1, exit.CodeGeneral, []string{"eu-east-1: delivered", "us-east-1: failed: auth, HTTP 401: bad [2Jlogin"}, []string{"did not arrive", "us-east-1"}, "\x1b"},
		{"one failed, one still waiting", []logPoll{testResult(at, "failed", refused, `{"region":"eu-east-1","state":"pending"}`), testResult(at, "failed", eu, refused)}, 2, exit.CodeGeneral, []string{"eu-east-1: delivered"}, []string{"us-east-1"}, "pending"},
		{"the region does not answer", []logPoll{testResult(at, "failed", eu, silent)}, 3, exit.CodeNetwork, []string{"eu-east-1: delivered", "us-east-1: no answer yet"}, []string{"no answer came in us-east-1", "may still arrive"}, "did not arrive"},
		{"the region answers late", []logPoll{testResult(at, "failed", eu, silent), testResult(at, "delivered", eu, us)}, 2, 0, []string{"us-east-1: delivered", "arrived."}, nil, "no answer"},
		{"one failed, one does not answer", []logPoll{testResult(at, "failed", strings.Replace(refused, "us-", "eu-", 1), silent)}, 3, exit.CodeGeneral, []string{"us-east-1: no answer yet"}, []string{"did not arrive in eu-east-1"}, ""},
		{"a region is missing", []logPoll{testResult(at, "delivered", eu)}, 3, exit.CodeNetwork, []string{"eu-east-1: delivered", "us-east-1: no answer yet"}, []string{"no answer came in us-east-1"}, "arrived."},
		{"a missing region comes later", []logPoll{testResult(at, "delivered", eu), testResult(at, "delivered", eu, us)}, 2, 0, []string{"us-east-1: delivered"}, nil, "no answer"},
		{"a result without regions", []logPoll{testResult(at, "delivered")}, 3, exit.CodeNetwork, nil, []string{"no answer came in eu-east-1, us-east-1"}, "arrived."},
		{"no answer in time", []logPoll{testResult(at, "pending", eu, pending)}, 3, exit.CodeNetwork, []string{"eu-east-1: delivered", "us-east-1: no answer yet"}, []string{"no answer", "us-east-1", "may still arrive", "lyngbak log-receivers get search"}, ""},
		{"never a result", []logPoll{noTest}, 3, exit.CodeNetwork, nil, []string{"no answer", "may still arrive"}, "arrived."},
		{"another test took its place", []logPoll{testResult("2026-12-28T10:00:06.000Z", "delivered", eu)}, 1, exit.CodeNetwork, nil, []string{"another test"}, "eu-east-1: delivered"},
		{"a state of a newer server", []logPoll{testResult(at, "skipped", `{"region":"eu-east-1","state":"skipped"}`, us)}, 1, exit.CodeGeneral, []string{"eu-east-1: skipped"}, []string{"eu-east-1"}, "arrived."},
		{"not tried", []logPoll{testResult(at, "not_tried", eu, untried)}, 1, exit.CodeNetwork, []string{"eu-east-1: delivered", "us-east-1: not tried: too_soon"}, []string{"not tried in us-east-1", "says nothing about", "lyngbak log-receivers test search"}, "did not arrive"},
		{"not tried, from an older server", []logPoll{testResult(at, "failed", eu, strings.Replace(untried, "not_tried", "failed", 1))}, 1, exit.CodeNetwork, []string{"us-east-1: not tried: too_soon"}, []string{"not tried in us-east-1"}, "did not arrive"},
		{"one failed, one not tried", []logPoll{testResult(at, "failed", strings.Replace(refused, "us-", "eu-", 1), untried)}, 1, exit.CodeGeneral, []string{"us-east-1: not tried"}, []string{"did not arrive in eu-east-1"}, "arrived."},
		{"a passing failure", []logPoll{{status: 503}, testResult(at, "delivered", eu, us)}, 2, 0, []string{"eu-east-1: delivered"}, nil, ""},
		{"rate limited for a moment", []logPoll{{status: 429, retryAfter: "0"}, testResult(at, "delivered", eu, us)}, 2, 0, []string{"eu-east-1: delivered"}, nil, ""},
		{"rate limited for longer", []logPoll{{status: 429, retryAfter: "130"}}, 1, exit.CodeNetwork, nil, []string{"was sent", "2m10s", "lyngbak log-receivers get search"}, ""},
		{"never readable", []logPoll{{status: 503}}, 3, exit.CodeNetwork, nil, []string{"was sent", "could not be read", "lyngbak log-receivers get search"}, ""},
		{"no longer allowed", []logPoll{{status: 403}}, 1, exit.CodePermissionDenied, nil, []string{"was sent"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fastLogTest(t)
			srv := setupLogs(t)
			srv.testAnswer, srv.polls = logTestSent, tc.polls
			r := runLogCmd(t, receivers("test", "search"), srv.URL, false, "")
			if tc.code == 0 {
				wantOK(t, r)
			} else {
				wantFailure(t, r, tc.code, tc.err...)
			}
			wantText(t, r.stdout, tc.out...)
			wantText(t, r.stderr, "eu-east-1, us-east-1")
			if tc.not != "" && strings.Contains(r.stdout+errText(r.err), tc.not) {
				t.Errorf("shows %q:\n%s%v", tc.not, r.stdout, r.err)
			}
			if srv.polled != tc.polled {
				t.Errorf("asked %d times, want %d", srv.polled, tc.polled)
			}
			srv.wantWrite(t, "POST /log_receivers/r-1/test", "")
		})
	}
}

func TestLogTestTooSoon(t *testing.T) {
	fastLogTest(t)
	srv := setupLogs(t)
	srv.status, srv.retryAfter = 429, "7"
	srv.errBody = `{"error":"This log receiver was tested a moment ago. Try again in 7 seconds."}`
	r := runLogCmd(t, receivers("test", "search"), srv.URL, false, "")
	wantFailure(t, r, exit.CodeNetwork, "Try again in 7 seconds.")
	if strings.Contains(errText(r.err), "arrive") || srv.polled != 0 {
		t.Errorf("reports a refused test as sent (%d reads): %v", srv.polled, r.err)
	}
	srv.wantWrite(t, "POST /log_receivers/r-1/test", "")
}

func TestLogTestOutdated(t *testing.T) {
	for _, tc := range []struct{ state, region, not string }{
		{"delivered", `{"region":"eu-east-1","state":"delivered"}`, "arrived"},
		{"failed", `{"region":"eu-east-1","state":"failed","error":{"class":"auth","status":401,"message":"denied"}}`, "did not arrive"},
		{"pending", `{"region":"eu-east-1","state":"delivered"},{"region":"us-east-1","state":"pending"}`, "arrive"},
	} {
		t.Run(tc.state, func(t *testing.T) {
			fastLogTest(t)
			srv := setupLogs(t)
			poll := testResult("2026-12-28T10:00:05Z", tc.state, tc.region)
			poll.fields = strings.Replace(poll.fields, `"outdated":false`, `"outdated":true`, 1)
			srv.testAnswer, srv.polls = logTestSent, []logPoll{poll}
			r := runLogCmd(t, receivers("test", "search"), srv.URL, false, "")
			wantFailure(t, r, exit.CodeNetwork, "earlier settings", "test again", "lyngbak log-receivers test search")
			wantText(t, r.stdout, "eu-east-1: ")
			if strings.Contains(r.stdout+r.err.Error(), tc.not) {
				t.Errorf("claims a result:\n%s%v", r.stdout, r.err)
			}
			if srv.polled != 1 {
				t.Errorf("asked %d times for a result that proves nothing", srv.polled)
			}
		})
	}
}

func TestLogTestWithoutAnyRegion(t *testing.T) {
	fastLogTest(t)
	srv := setupLogs(t)
	srv.testAnswer = `{"regions":[],"sent_at":"2026-12-28T10:00:05Z"}`
	srv.polls = []logPoll{testResult("2026-12-28T10:00:05Z", "delivered")}
	r := runLogCmd(t, receivers("test", "search"), srv.URL, false, "")
	wantFailure(t, r, exit.CodeNetwork, "no answer came within")
	if strings.Contains(r.stdout, "arrived") || srv.polled != 3 {
		t.Errorf("asked %d times:\n%s", srv.polled, r.stdout)
	}
}

func TestLogTestCleansRegionCodes(t *testing.T) {
	for _, sentAt := range []string{"", `,"sent_at":"2026-12-28T10:00:05Z"`} {
		fastLogTest(t)
		srv := setupLogs(t)
		srv.testAnswer, srv.polls = `{"regions":["eu\u001b[31m","us\u202e"]`+sentAt+`}`, []logPoll{{fields: `"test":null`}}
		r := runLogCmd(t, receivers("test", "search"), srv.URL, false, "")
		all := r.stdout + r.stderr + errText(r.err)
		wantText(t, all, "eu [31m, us")
		if strings.ContainsAny(all, "\x1b\u202e") {
			t.Errorf("prints control characters: %q", all)
		}
	}
}

func TestLogTestStopsAfterItsTime(t *testing.T) {
	total := time.Duration(0)
	for _, delay := range logTestDelays {
		total += delay
	}
	if total > logTestWait || logTestWait != 30*time.Second || total < 21*time.Second || len(logTestDelays) > 10 {
		t.Errorf("%d requests over %s, limit %s; the API gives its own verdict after 20s", len(logTestDelays), total, logTestWait)
	}
	fastLogTest(t)
	logTestDelays, logTestWait = []time.Duration{time.Millisecond, time.Hour}, 50*time.Millisecond
	srv := setupLogs(t)
	srv.testAnswer, srv.polls = logTestSent, []logPoll{{fields: `"test":null`}}
	wantFailure(t, runLogCmd(t, receivers("test", "search"), srv.URL, false, ""), exit.CodeNetwork, "no answer")
}

func TestLogTestWaitsAsLongAsTold(t *testing.T) {
	fastLogTest(t)
	srv := setupLogs(t)
	srv.testAnswer, srv.polls = logTestSent, []logPoll{{status: 429, retryAfter: "1"}, testResult("2026-12-28T10:00:05Z", "delivered", `{"region":"eu-east-1","state":"delivered"},{"region":"us-east-1","state":"delivered"}`)}
	start := time.Now()
	wantOK(t, runLogCmd(t, receivers("test", "search"), srv.URL, false, ""))
	if waited := time.Since(start); waited < time.Second {
		t.Errorf("asked again after %s", waited)
	}
}

func TestLogTestCanBeInterrupted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a process cannot send itself an interrupt")
	}
	fastLogTest(t)
	logTestDelays = []time.Duration{time.Millisecond, time.Hour}
	srv := setupLogs(t)
	srv.testAnswer, srv.polls = logTestSent, []logPoll{{fields: `"test":null`}}
	srv.onPoll = func() {
		self, err := os.FindProcess(os.Getpid())
		if err == nil {
			err = self.Signal(os.Interrupt)
		}
		if err != nil {
			t.Error(err)
		}
	}
	wantFailure(t, runLogCmd(t, receivers("test", "search"), srv.URL, false, ""), exit.CodeCancelled, "stopped waiting", "was sent", "lyngbak log-receivers get search")
}

func TestLogReceiversGetShowsDelivery(t *testing.T) {
	t.Setenv("TZ", "UTC")
	srv := setupLogs(t)
	srv.polls = []logPoll{{fields: logFailingJSON + `,"test":{"state":"failed","sent_at":"2026-12-28T10:00:05Z","outdated":true,"regions":[{"region":"eu-east-1","state":"failed","error":{"class":"dns","status":null,"message":"not found"}}]}`}}
	r := runLogCmd(t, receivers("get", "search"), srv.URL, false, "")
	wantOK(t, r)
	wantText(t, r.stdout, "failing since "+formatTimestamp("2026-12-28T09:00:00Z"), "Last delivery:  "+formatTimestamp("2026-12-28T08:59:00Z"),
		"auth, HTTP 401: no [31mentry [0m State: delivering 2J", "3.0Mi", formatTimestamp("2026-12-29T09:00:00Z"),
		"1200 delivered, 3 refused, 4 expired, 5 over the limit", "eu-east-1: failing", "auth, HTTP 401: denied", "us-east-1: delivering", "dns: not found", "with earlier settings")
	for _, bad := range []string{"\x1b", "\u009b", "\u202e", "\nState: delivering"} {
		if strings.Contains(r.stdout, bad) {
			t.Errorf("prints %q:\n%s", bad, r.stdout)
		}
	}

	srv = setupLogs(t)
	srv.polls = []logPoll{{fields: `"state":"never_delivered","status":{"state":"never_delivered","failing_since":null,"last_delivery_at":null,"last_error":null,"backlog_bytes":0,"last_24_hours":{"delivered":0,"refused":0,"expired":0,"over_limit":0},"regions":[]},"test":null`}}
	r = runLogCmd(t, receivers("get", "search"), srv.URL, false, "")
	wantOK(t, r)
	wantText(t, r.stdout, "nothing sent yet", "Last delivery:  -", "Last error:     -", "Waiting:        nothing", "Last test:      -")

	srv = setupLogs(t)
	r = runLogCmd(t, receivers("get", "search"), srv.URL, false, "")
	wantOK(t, r)
	wantText(t, r.stdout, "active")
	if strings.Contains(r.stdout, "Last delivery") || strings.Contains(r.stdout, "Last test") {
		t.Errorf("claims a delivery state an old server did not give:\n%s", r.stdout)
	}
}

func TestLogReceiversShowTheState(t *testing.T) {
	for state, want := range map[string]string{
		"never_delivered": "nothing sent yet", "delivering": "delivering", "backlog": "lines waiting", "refused": "some lines refused", "failing": "failing",
		"expired": "failing, losing lines", "paused": "paused", "not_sending": "not sending", "unknown": "unknown", "half_open": "half_open", `new\u001b[2Jer`: "new [2Jer",
	} {
		srv := setupLogs(t)
		srv.receivers = "[" + withFields(logSearchJSON, `"state":"`+state+`"`) + "]"
		r := runLogCmd(t, receivers(), srv.URL, false, "")
		wantOK(t, r)
		wantText(t, r.stdout, "│ "+want+" ")
		if strings.Contains(r.stdout, "active") {
			t.Errorf("%s: also shows the old state:\n%s", state, r.stdout)
		}
	}
}

func TestLogReceiverStatusPassesThroughJSON(t *testing.T) {
	srv := setupLogs(t)
	jsonMode(t)
	srv.receivers = "[" + withFields(logSearchJSON, `"state":"half_open"`) + "]"
	raw := strings.NewReplacer(`\u009b`, "\u009b", `\u202e`, "\u202e").Replace(logFailingJSON)
	srv.polls = []logPoll{{fields: raw + `,"test":null`}}
	r := runLogCmd(t, receivers("list"), srv.URL, false, "")
	wantOK(t, r)
	if item := jsonArray(t, r.stdout)[0]; item["state"] != "half_open" {
		t.Errorf("item = %v", item)
	}
	r = runLogCmd(t, receivers("get", "search"), srv.URL, false, "")
	wantOK(t, r)
	obj := jsonObject(t, r.stdout)
	status, _ := obj["status"].(map[string]any)
	lastError, _ := status["last_error"].(map[string]any)
	if test, given := obj["test"]; !given || test != nil || status["new_field"] != "kept" || lastError["message"] != "no \x1b[31mentry\x1b[0m\nState: delivering\u009b2J\u202e" {
		t.Errorf("obj = %v", obj)
	}
	for _, bad := range []string{"\x1b", "\u009b", "\u202e"} {
		if strings.Contains(r.stdout, bad) {
			t.Errorf("the JSON holds a raw %q", bad)
		}
	}

	srv.polls = nil
	r = runLogCmd(t, receivers("get", "search"), srv.URL, false, "")
	wantOK(t, r)
	for _, field := range []string{"state", "status", "test"} {
		if _, given := jsonObject(t, r.stdout)[field]; given {
			t.Errorf("invents %s for an old server", field)
		}
	}
}
