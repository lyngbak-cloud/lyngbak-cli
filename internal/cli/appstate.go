// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import "strings"

type stateClass int

const (
	stateInProgress stateClass = iota
	stateRunning
	stateStopped
	stateSleeping
	stateTrouble
)

// appStateClass classifies an app's state for lifecycle commands. The API
// reports platform lifecycle states while an app changes and Kubernetes
// statuses once it is up, so anything not listed here (including empty
// and unknown values) counts as still in progress.
func appStateClass(state string) stateClass {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "running":
		return stateRunning
	case "stopped":
		return stateStopped
	case "sleeping":
		return stateSleeping
	case "failed", "problem", "blocked":
		return stateTrouble
	}
	return stateInProgress
}
