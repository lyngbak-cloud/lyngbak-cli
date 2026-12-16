// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

// Package target resolves missing or partial target information
// (workspace, project, app) by walking layers in a fixed order; flag →
// env → project-local config → global config → auto-select-sole → TTY
// prompt → error; and returning the first non-empty value.
//
// The cli layer supplies the project-local layer (.lyngbak.yaml) through
// Spec.ProjectLocal so target stays free of file formats.
package target

import (
	"context"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/envvar"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// Spec describes a single resolution. Callers wire flag value, env-var
// name, the human prompt text, and (optional) auto-select / list-choices
// callbacks. Nil callbacks mean "skip that layer".
type Spec struct {
	// FlagValue is the literal command-line flag value (e.g. cobra's
	// `--project` flag). Empty means "flag not provided".
	FlagValue string
	// EnvVarName is the environment variable consulted after FlagValue.
	// Empty means "skip the env layer".
	EnvVarName string
	Noun       string
	FlagName   string
	// PromptText is the question shown to the user on the TTY prompt
	// layer. Required when ListChoices is non-nil.
	PromptText string
	// AutoSelect, when non-nil, is called to attempt automatic
	// selection (e.g., "if user has exactly one project, pick it").
	// Returning (value, true, nil) means "use this value". Returning
	// ("", false, nil) means "could not auto-select; try next layer".
	// Errors short-circuit the chain.
	AutoSelect func(ctx context.Context) (string, bool, error)
	// ListChoices, when non-nil, populates the TTY prompt layer with a
	// numbered selection menu. The user types a number; the matching
	// Choice.ID is returned.
	ListChoices func(ctx context.Context) ([]Choice, error)
	// Prompt, when non-nil, renders the selection menu and reads the
	// user's choice. The cli layer supplies it so that terminal I/O lives
	// in cli and the cli→target dependency direction is preserved. Only
	// invoked when stdin is a TTY and ListChoices is set.
	Prompt Picker
	// ProjectLocal, when non-nil, supplies the project-local layer (the
	// directory's .lyngbak.yaml). Returning (value, true, nil) means "use
	// this value"; errors short-circuit the chain.
	ProjectLocal func(ctx context.Context) (string, bool, error)
}

// Layer names the precedence layer that produced a resolved value.
type Layer int

const (
	LayerFlag Layer = iota + 1
	LayerEnv
	LayerProjectLocal
	LayerGlobal
	LayerAutoSelect
	LayerPrompt
)

// Picker renders a numbered selection menu for the given choices and
// returns the chosen Choice.ID. It is the seam by which the cli layer
// supplies terminal I/O to the target resolver.
type Picker func(promptText string, choices []Choice) (string, error)

// Choice is one row in the TTY prompt's selection menu.
type Choice struct {
	ID    string
	Label string
}

// Resolve walks the 7-layer precedence chain and returns the
// first non-empty value, or an *exit.Error if no layer produces one
// and there is no TTY for the prompt fallback.
//
// Layer order:
//
//  1. spec.FlagValue (if non-empty after TrimSpace)
//  2. os.Getenv(spec.EnvVarName) (if EnvVarName non-empty and value non-empty)
//  3. spec.ProjectLocal (if non-nil and returns found=true)
//  4. global config (no-op stub)
//  5. spec.AutoSelect (if non-nil and returns found=true)
//  6. TTY prompt via spec.ListChoices + spec.Prompt (if both non-nil and stdin is a TTY)
//  7. exit error
func Resolve(ctx context.Context, spec Spec) (string, error) {
	v, _, err := resolveLayerWith(ctx, spec, os.Stdin)
	return v, err
}

// ResolveLayer is Resolve that also reports which layer answered, so a
// caller can treat a project-local value differently from a flag.
func ResolveLayer(ctx context.Context, spec Spec) (string, Layer, error) {
	return resolveLayerWith(ctx, spec, os.Stdin)
}

// resolveWith threads stdin through so tests can drive the TTY-gate
// decision.
func resolveWith(ctx context.Context, spec Spec, in *os.File) (string, error) {
	v, _, err := resolveLayerWith(ctx, spec, in)
	return v, err
}

func resolveLayerWith(ctx context.Context, spec Spec, in *os.File) (string, Layer, error) {
	if v := strings.TrimSpace(spec.FlagValue); v != "" {
		return v, LayerFlag, nil
	}
	if spec.EnvVarName != "" {
		if v := envvar.Get(spec.EnvVarName); v != "" {
			return v, LayerEnv, nil
		}
	}
	if spec.ProjectLocal != nil {
		v, found, err := spec.ProjectLocal(ctx)
		if err != nil {
			return "", 0, err
		}
		if v = strings.TrimSpace(v); found && v != "" {
			return v, LayerProjectLocal, nil
		}
	}
	if v, ok := loadGlobalConfig(spec); ok {
		return v, LayerGlobal, nil
	}
	if spec.AutoSelect != nil {
		v, found, err := spec.AutoSelect(ctx)
		if err != nil {
			return "", 0, err
		}
		if found {
			return strings.TrimSpace(v), LayerAutoSelect, nil
		}
	}
	if spec.ListChoices != nil && spec.Prompt != nil && in != nil && term.IsTerminal(int(in.Fd())) {
		v, err := promptFromChoices(ctx, spec)
		return v, LayerPrompt, err
	}
	return "", 0, exit.New(exit.CodeUsage, unresolvedMessage(spec))
}

// loadGlobalConfig is a no-op stub: no app target is kept in the global
// config.
func loadGlobalConfig(spec Spec) (string, bool) {
	_ = spec
	return "", false
}

// promptFromChoices fetches the choices, handles the empty-result case,
// and delegates rendering and selection to spec.Prompt.
func promptFromChoices(ctx context.Context, spec Spec) (string, error) {
	choices, err := spec.ListChoices(ctx)
	if err != nil {
		return "", err
	}
	if len(choices) == 0 {
		return "", exit.New(exit.CodeUsage, "no "+spec.PromptText+" available; create one via the Lyngbak dashboard")
	}
	return spec.Prompt(spec.PromptText, choices)
}

func unresolvedMessage(spec Spec) string {
	noun := spec.Noun
	if noun == "" {
		noun = "target"
	}
	var ways []string
	if spec.FlagName != "" {
		ways = append(ways, "pass "+spec.FlagName)
	}
	if spec.EnvVarName != "" {
		ways = append(ways, "set $"+spec.EnvVarName)
	}
	if len(ways) == 0 {
		return "could not resolve the " + noun
	}
	return "could not resolve the " + noun + "; " + strings.Join(ways, " or ")
}
