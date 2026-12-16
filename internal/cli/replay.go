// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import "sync"

type promptAnswer struct {
	prompt string
	value  string
}

type answerLog struct {
	mu       sync.Mutex
	recorded []promptAnswer
	pending  []promptAnswer
}

var answers = &answerLog{}

func (l *answerLog) record(prompt, value string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.recorded = append(l.recorded, promptAnswer{prompt, value})
}

func (l *answerLog) next(prompt string, accept func(string) bool) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.pending) == 0 {
		return "", false
	}
	head := l.pending[0]
	if head.prompt != prompt || !accept(head.value) {
		l.pending = nil
		return "", false
	}
	l.pending = l.pending[1:]
	return head.value, true
}

func (l *answerLog) replayRecorded() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pending, l.recorded = l.recorded, nil
}

func (l *answerLog) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pending, l.recorded = nil, nil
}
