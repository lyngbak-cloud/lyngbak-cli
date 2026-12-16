// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package target

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

func TestResolveFlagWinsAboveAll(t *testing.T) {
	t.Setenv("LYNGBAK_X", "from-env")
	got, err := resolveWith(context.Background(), Spec{
		FlagValue:  "from-flag",
		EnvVarName: "LYNGBAK_X",
		AutoSelect: func(ctx context.Context) (string, bool, error) { return "from-auto", true, nil },
	}, nil)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got != "from-flag" {
		t.Errorf("got %q, want from-flag (flag must beat env + auto)", got)
	}
}

func TestResolveEnvWinsBelowFlagAboveAuto(t *testing.T) {
	t.Setenv("LYNGBAK_X", "from-env")
	got, err := resolveWith(context.Background(), Spec{
		EnvVarName: "LYNGBAK_X",
		AutoSelect: func(ctx context.Context) (string, bool, error) { return "from-auto", true, nil },
	}, nil)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got != "from-env" {
		t.Errorf("got %q, want from-env (env must beat auto when flag empty)", got)
	}
}

func TestResolveEnvWhitespaceTrimmedAndSkipped(t *testing.T) {
	t.Setenv("LYNGBAK_X", "   ")
	got, err := resolveWith(context.Background(), Spec{
		EnvVarName: "LYNGBAK_X",
		AutoSelect: func(ctx context.Context) (string, bool, error) { return "from-auto", true, nil },
	}, nil)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got != "from-auto" {
		t.Errorf("got %q, want from-auto (whitespace-only env should be treated as empty)", got)
	}
}

func TestResolveAutoSelectWinsWhenFlagAndEnvEmpty(t *testing.T) {
	got, err := resolveWith(context.Background(), Spec{
		AutoSelect: func(ctx context.Context) (string, bool, error) { return "sole-item", true, nil },
	}, nil)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got != "sole-item" {
		t.Errorf("got %q, want sole-item", got)
	}
}

func TestResolveAutoSelectFoundFalseFallsThrough(t *testing.T) {
	// With no ListChoices and no TTY, the next layer is the error.
	_, err := resolveWith(context.Background(), Spec{
		PromptText: "Select a project:",
		Noun:       "project",
		AutoSelect: func(ctx context.Context) (string, bool, error) { return "", false, nil },
	}, nil)
	if err == nil {
		t.Fatalf("expected error when all layers empty")
	}
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeUsage {
		t.Errorf("expected CodeUsage error, got %v", err)
	}
	if got := err.Error(); got != "could not resolve the project" {
		t.Errorf("error = %q", got)
	}
}

func TestResolveAutoSelectErrorShortCircuits(t *testing.T) {
	sentinel := errors.New("api down")
	_, err := resolveWith(context.Background(), Spec{
		AutoSelect: func(ctx context.Context) (string, bool, error) { return "", false, sentinel },
	}, nil)
	if !errors.Is(err, sentinel) {
		t.Errorf("err should propagate AutoSelect error, got %v", err)
	}
}

// Selection parsing (number → ID, out-of-range, cancel) is tested in the
// cli package against selectFromList, the actual Picker.

func TestPromptFromChoicesDelegatesToPicker(t *testing.T) {
	var gotPrompt string
	var gotChoices []Choice
	got, err := promptFromChoices(context.Background(), Spec{
		PromptText: "Select a project:",
		ListChoices: func(ctx context.Context) ([]Choice, error) {
			return []Choice{{ID: "p1", Label: "alpha"}, {ID: "p2", Label: "beta"}}, nil
		},
		Prompt: func(promptText string, choices []Choice) (string, error) {
			gotPrompt, gotChoices = promptText, choices
			return choices[1].ID, nil
		},
	})
	if err != nil {
		t.Fatalf("promptFromChoices: %v", err)
	}
	if got != "p2" {
		t.Errorf("got %q, want p2 (Picker's return must be passed through)", got)
	}
	if gotPrompt != "Select a project:" {
		t.Errorf("Picker received prompt %q", gotPrompt)
	}
	if len(gotChoices) != 2 || gotChoices[0].ID != "p1" {
		t.Errorf("Picker received choices %+v", gotChoices)
	}
}

func TestPromptFromChoicesZeroChoices(t *testing.T) {
	// Empty result is handled in target, before the Picker is consulted.
	pickerCalled := false
	_, err := promptFromChoices(context.Background(), Spec{
		PromptText: "project",
		ListChoices: func(ctx context.Context) ([]Choice, error) {
			return []Choice{}, nil
		},
		Prompt: func(string, []Choice) (string, error) {
			pickerCalled = true
			return "", nil
		},
	})
	if err == nil {
		t.Fatalf("expected error for zero choices")
	}
	if pickerCalled {
		t.Errorf("Picker must not be called when there are no choices")
	}
	if !strings.Contains(err.Error(), "no project available") {
		t.Errorf("error should mention zero-state, got %q", err.Error())
	}
}

func TestPromptFromChoicesListErrorPropagates(t *testing.T) {
	sentinel := errors.New("list failed")
	_, err := promptFromChoices(context.Background(), Spec{
		PromptText: "project",
		ListChoices: func(ctx context.Context) ([]Choice, error) {
			return nil, sentinel
		},
		Prompt: func(string, []Choice) (string, error) { return "", nil },
	})
	if !errors.Is(err, sentinel) {
		t.Errorf("ListChoices error should propagate, got %v", err)
	}
}

func TestResolveErrorWhenAllLayersFail(t *testing.T) {
	_, err := resolveWith(context.Background(), Spec{
		PromptText: "Select a compute:",
		Noun:       "compute",
	}, nil)
	if err == nil {
		t.Fatalf("expected error when no layer produces a value")
	}
	var ee *exit.Error
	if !errors.As(err, &ee) || ee.Code != exit.CodeUsage {
		t.Errorf("expected CodeUsage error, got %v", err)
	}
	if !strings.Contains(err.Error(), "compute") {
		t.Errorf("error should reference 'compute', got %q", err.Error())
	}
}

func TestGlobalLayerIsANoop(t *testing.T) {
	if v, ok := loadGlobalConfig(Spec{}); v != "" || ok {
		t.Errorf("loadGlobalConfig stub returned (%q, %v); want (\"\", false)", v, ok)
	}
}

func TestProjectLocalLayerOrder(t *testing.T) {
	local := func(context.Context) (string, bool, error) { return "from-link", true, nil }
	auto := func(context.Context) (string, bool, error) { return "from-auto", true, nil }
	cases := []struct {
		name      string
		flag, env string
		wantValue string
		wantLayer Layer
	}{
		{"flag beats the link", "from-flag", "", "from-flag", LayerFlag},
		{"env beats the link", "", "from-env", "from-env", LayerEnv},
		{"link beats auto-select", "", "", "from-link", LayerProjectLocal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TARGET_TEST_APP", tc.env)
			v, layer, err := resolveLayerWith(context.Background(), Spec{
				FlagValue: tc.flag, EnvVarName: "TARGET_TEST_APP", ProjectLocal: local, AutoSelect: auto,
			}, nil)
			if err != nil || v != tc.wantValue || layer != tc.wantLayer {
				t.Errorf("got %q layer %d err %v, want %q layer %d", v, layer, err, tc.wantValue, tc.wantLayer)
			}
		})
	}
}

func TestProjectLocalLayerFallsThroughAndShortCircuits(t *testing.T) {
	v, layer, err := resolveLayerWith(context.Background(), Spec{
		ProjectLocal: func(context.Context) (string, bool, error) { return "", false, nil },
		AutoSelect:   func(context.Context) (string, bool, error) { return "from-auto", true, nil },
	}, nil)
	if err != nil || v != "from-auto" || layer != LayerAutoSelect {
		t.Errorf("no link: got %q layer %d err %v, want auto-select", v, layer, err)
	}
	boom := errors.New("broken link file")
	_, _, err = resolveLayerWith(context.Background(), Spec{
		ProjectLocal: func(context.Context) (string, bool, error) { return "", false, boom },
		AutoSelect:   func(context.Context) (string, bool, error) { return "from-auto", true, nil },
	}, nil)
	if !errors.Is(err, boom) {
		t.Errorf("err = %v, want the link error", err)
	}
}

func TestResolveExportedForcesNoTTY(t *testing.T) {
	// The public Resolve() uses os.Stdin which under `go test` is /dev/null
	// (not a TTY). With no flag, no env, no auto, and no list-choices,
	// it should fall through to the error layer.
	_, err := Resolve(context.Background(), Spec{PromptText: "x"})
	if err == nil {
		t.Fatalf("expected error from public Resolve")
	}
}

func TestUnresolvedMessageNamesFlagAndEnv(t *testing.T) {
	_, err := resolveWith(context.Background(), Spec{
		EnvVarName: "LYNGBAK_APP",
		Noun:       "app",
		FlagName:   "--app",
		PromptText: "Select an app:",
	}, nil)
	want := "could not resolve the app; pass --app or set $LYNGBAK_APP"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
}
