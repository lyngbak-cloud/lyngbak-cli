// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import "testing"

func TestAppStateClass(t *testing.T) {
	cases := map[string]stateClass{
		"running":           stateRunning,
		"RUNNING":           stateRunning,
		" stopped ":         stateStopped,
		"sleeping":          stateSleeping,
		"failed":            stateTrouble,
		"problem":           stateTrouble,
		"blocked":           stateTrouble,
		"pending":           stateInProgress,
		"assigned":          stateInProgress,
		"start_scheduled":   stateInProgress,
		"started":           stateInProgress,
		"deploying":         stateInProgress,
		"cloning":           stateInProgress,
		"stop_scheduled":    stateInProgress,
		"restart_scheduled": stateInProgress,
		"":                  stateInProgress,
		"crashloopbackoff":  stateInProgress,
	}
	for state, want := range cases {
		if got := appStateClass(state); got != want {
			t.Errorf("appStateClass(%q) = %v, want %v", state, got, want)
		}
	}
}
