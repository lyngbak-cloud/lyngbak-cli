// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/credentials"
)

func newCompletionRoot(out, errOut *bytes.Buffer) *cobra.Command {
	root := &cobra.Command{Use: "lyngbak", SilenceUsage: true, SilenceErrors: true}
	root.SetOut(out)
	root.SetErr(errOut)
	Register(root)
	return root
}

func runRoot(t *testing.T, args ...string) (string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	root := newCompletionRoot(&out, &errOut)
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		t.Fatalf("lyngbak %s: %v", strings.Join(args, " "), err)
	}
	return out.String(), errOut.String()
}

func TestCompletionScripts(t *testing.T) {
	withTempHome(t)
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		t.Run(shell, func(t *testing.T) {
			out, _ := runRoot(t, "completion", shell)
			if !strings.Contains(out, "lyngbak") {
				t.Fatalf("%s script does not mention lyngbak:\n%s", shell, out)
			}
		})
	}
}

func TestCompletionHelpHasInstallSteps(t *testing.T) {
	withTempHome(t)
	out, _ := runRoot(t, "completion", "--help")
	for _, want := range []string{
		"source <(lyngbak completion bash)",
		"bash_completion.d",
		`lyngbak completion zsh > "${fpath[1]}/_lyngbak"`,
		"~/.config/fish/completions/lyngbak.fish",
		"Invoke-Expression",
		"$PROFILE",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("completion help lacks %q", want)
		}
	}
}

func completeLines(t *testing.T, args ...string) ([]string, string) {
	t.Helper()
	out, errOut := runRoot(t, append([]string{cobra.ShellCompRequestCmd}, args...)...)
	if rest, ok := strings.CutPrefix(errOut, "Completion ended with directive: "); ok {
		_, errOut, _ = strings.Cut(rest, "\n")
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) == 0 || !strings.HasPrefix(lines[len(lines)-1], ":") {
		t.Fatalf("no directive in completion output:\n%s", out)
	}
	return lines[:len(lines)-1], errOut
}

func names(lines []string) []string {
	var ns []string
	for _, l := range lines {
		n, _, _ := strings.Cut(l, "\t")
		ns = append(ns, n)
	}
	return ns
}

func TestCompleteCommandsAndFlags(t *testing.T) {
	withTempHome(t)
	tests := []struct {
		args []string
		want []string
		not  []string
	}{
		{args: []string{"ap"}, want: []string{"apps"}, not: []string{"logs"}},
		{args: []string{"apps", "st"}, want: []string{"start", "stop"}, not: []string{"get"}},
		{args: []string{"apps", "get", "--"}, want: []string{"--workspace", "--project"}},
		{args: []string{"logs", "--wo"}, want: []string{"--workspace"}},
		{args: []string{"comp"}, want: []string{"completion"}},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			lines, _ := completeLines(t, tt.args...)
			got := strings.Join(names(lines), " ")
			for _, w := range tt.want {
				if !contains(names(lines), w) {
					t.Errorf("want %q in %q", w, got)
				}
			}
			for _, n := range tt.not {
				if contains(names(lines), n) {
					t.Errorf("did not want %q in %q", n, got)
				}
			}
		})
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

type completionServer struct {
	hits   atomic.Int32
	status int
	hang   bool
}

func (s *completionServer) handler(w http.ResponseWriter, r *http.Request) {
	s.hits.Add(1)
	if s.hang {
		<-r.Context().Done()
		return
	}
	if s.status != 0 {
		w.WriteHeader(s.status)
		_, _ = w.Write([]byte(`{"error":"boom"}`))
		return
	}
	switch r.URL.Path {
	case "/workspaces":
		_, _ = w.Write([]byte(`[{"uuid":"` + testWorkspace + `","name":"Personal"},{"uuid":"` + otherWorkspace + `","name":"Team"}]`))
	case "/apps":
		if r.Header.Get("X-Workspace-Id") == otherWorkspace {
			_, _ = w.Write([]byte(`[{"uuid":"a3","name":"team-api","state":"running"}]`))
			return
		}
		_, _ = w.Write([]byte(`[{"uuid":"a1","name":"web","state":"running"},{"uuid":"a2","name":"worker","state":"stopped"}]`))
	case "/projects":
		_, _ = w.Write([]byte(`[{"uuid":"p1","name":"shop","description":"Online shop"},{"uuid":"p2","name":"blog"}]`))
	default:
		http.NotFound(w, r)
	}
}

func withCompletionServer(t *testing.T, s *completionServer, token string) {
	t.Helper()
	withTempHome(t)
	t.Setenv(credentials.EnvToken, token)
	srv := httptest.NewServer(http.HandlerFunc(s.handler))
	t.Cleanup(srv.Close)
	oldClient, oldTimeout := completionClient, completionTimeout
	completionClient = func(tok string) *api.Client { return api.NewClient(tok, api.WithBaseURL(srv.URL)) }
	completionTimeout = 200 * time.Millisecond
	t.Cleanup(func() { completionClient, completionTimeout = oldClient, oldTimeout })
}

func TestCompleteNames(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want []string
	}{
		{"apps get positional", []string{"apps", "get", ""}, []string{"web\trunning", "worker\tstopped"}},
		{"logs positional prefix", []string{"logs", "wo"}, []string{"worker\tstopped"}},
		{"second positional", []string{"cronjobs", "update", "nightly", "w"}, []string{"web\trunning", "worker\tstopped"}},
		{"first positional of NAME APP", []string{"cronjobs", "update", ""}, nil},
		{"positional after app given", []string{"apps", "get", "web", ""}, nil},
		{"app flag", []string{"vars", "set", "--app", "we"}, []string{"web\trunning"}},
		{"project flag", []string{"apps", "list", "--project", ""}, []string{"shop\tOnline shop", "blog"}},
		{"project flag prefix", []string{"apps", "list", "-p", "b"}, []string{"blog"}},
		{"workspace flag", []string{"logs", "-w", ""}, []string{testWorkspace + "\tPersonal", otherWorkspace + "\tTeam"}},
		{"workspace persistent flag", []string{"vars", "list", "--workspace", otherWorkspace}, []string{otherWorkspace + "\tTeam"}},
		{"workspace on the line", []string{"apps", "get", "-w", otherWorkspace, ""}, []string{"team-api\trunning"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withCompletionServer(t, &completionServer{}, "tok")
			lines, errOut := completeLines(t, tt.args...)
			if strings.Join(lines, "|") != strings.Join(tt.want, "|") {
				t.Fatalf("got %q, want %q", lines, tt.want)
			}
			if errOut != "" {
				t.Fatalf("stderr: %q", errOut)
			}
		})
	}
}

func TestCompleteNamesDirective(t *testing.T) {
	withCompletionServer(t, &completionServer{}, "tok")
	out, _ := runRoot(t, cobra.ShellCompRequestCmd, "apps", "get", "")
	if !strings.HasSuffix(strings.TrimSpace(out), ":4") {
		t.Fatalf("want ShellCompDirectiveNoFileComp, got:\n%s", out)
	}
}

func TestCompleteNamesSilentOnFailure(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		hang    bool
		token   string
		noHits  bool
		unpin   bool
		maxTime time.Duration
	}{
		{name: "signed out", token: "", noHits: true},
		{name: "no workspace", token: "tok", unpin: true},
		{name: "unauthorized", status: http.StatusUnauthorized, token: "tok"},
		{name: "server error", status: http.StatusInternalServerError, token: "tok"},
		{name: "hangs", hang: true, token: "tok", maxTime: 2 * time.Second},
	}
	for _, tt := range tests {
		for _, args := range [][]string{{"apps", "get", ""}, {"logs", "-w", ""}, {"apps", "list", "--project", ""}} {
			t.Run(tt.name+" "+strings.Join(args, " "), func(t *testing.T) {
				s := &completionServer{status: tt.status, hang: tt.hang}
				withCompletionServer(t, s, tt.token)
				if tt.unpin {
					t.Setenv("LYNGBAK_WORKSPACE", "")
					stdinInteractive = func() bool { return true }
				}
				start := time.Now()
				lines, errOut := completeLines(t, args...)
				if tt.unpin && args[1] == "-w" {
					if len(lines) != 2 {
						t.Fatalf("workspace list needs no pin, got %q", lines)
					}
				} else if len(lines) != 0 {
					t.Fatalf("want no suggestions, got %q", lines)
				}
				if errOut != "" {
					t.Fatalf("stderr: %q", errOut)
				}
				if tt.noHits && s.hits.Load() != 0 {
					t.Fatalf("server called %d times", s.hits.Load())
				}
				if tt.unpin && args[1] != "-w" && s.hits.Load() != 0 {
					t.Fatalf("server called %d times without a workspace", s.hits.Load())
				}
				if tt.maxTime != 0 && time.Since(start) > tt.maxTime {
					t.Fatalf("took %s", time.Since(start))
				}
				dir, err := credentials.Dir()
				if err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(dir); !os.IsNotExist(err) {
					t.Fatalf("completion wrote to %s", dir)
				}
			})
		}
	}
}

func TestAppArgIndex(t *testing.T) {
	var out, errOut bytes.Buffer
	root := newCompletionRoot(&out, &errOut)
	tests := []struct {
		path []string
		idx  int
		ok   bool
	}{
		{[]string{"apps", "get"}, 0, true},
		{[]string{"apps", "restart"}, 0, true},
		{[]string{"apps", "create"}, 0, false},
		{[]string{"logs"}, 0, true},
		{[]string{"deploy"}, 0, true},
		{[]string{"domains", "add"}, 1, true},
		{[]string{"deployments", "cancel"}, 1, true},
		{[]string{"vars", "set"}, 0, false},
		{[]string{"services", "mount"}, 0, false},
		{[]string{"project", "get"}, 0, false},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.path, " "), func(t *testing.T) {
			cmd, _, err := root.Find(tt.path)
			if err != nil {
				t.Fatal(err)
			}
			idx, ok := appArgIndex(root, cmd)
			if idx != tt.idx || ok != tt.ok {
				t.Fatalf("got (%d, %v), want (%d, %v)", idx, ok, tt.idx, tt.ok)
			}
		})
	}
}
