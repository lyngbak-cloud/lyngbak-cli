// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
)

// streamIdleTimeout ends an event stream that has sent nothing, not even a
// keep-alive, for this long: a half-open connection would otherwise hang
// the command forever. A var so tests can shorten it.
var streamIdleTimeout = 5 * time.Minute

// maxStreamLine caps one line of an event stream.
const maxStreamLine = 1 << 20

// streamEvents opens path as a Server-Sent Events stream (`event: <name>` plus one JSON `data:` line per event) and
// calls fn with each event named event, or unnamed, decoded as T. It
// returns when the server closes the stream (nil), fn returns an error
// (that error), or ctx ends (a CodeCancelled error). The client timeout
// does not apply, since a stream can run for many minutes; instead it
// fails after streamIdleTimeout without data, or on a line over
// maxStreamLine. what names the stream in errors ("build log").
func streamEvents[T any](c *Client, ctx context.Context, path, event, what string, fn func(T) error) error {
	h := *c.http
	h.Timeout = 0
	sctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var idle atomic.Bool
	watchdog := time.AfterFunc(streamIdleTimeout, func() {
		idle.Store(true)
		cancel()
	})
	defer watchdog.Stop()
	idleErr := func() error {
		return exit.New(exit.CodeNetwork, fmt.Sprintf("%s stream timed out: no data from lyngbak API for %s", what, streamIdleTimeout))
	}

	resp, err := c.open(sctx, &h, path, "text/event-stream")
	if err != nil {
		if idle.Load() && ctx.Err() == nil {
			return idleErr()
		}
		return err
	}
	defer resp.Body.Close()

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), maxStreamLine)
	var name string
	var data []string
	for sc.Scan() {
		watchdog.Reset(streamIdleTimeout)
		line := strings.TrimRight(sc.Text(), "\r")
		switch {
		case line == "":
			if len(data) > 0 && (name == "" || name == event) {
				var ev T
				if err := json.Unmarshal([]byte(strings.Join(data, "\n")), &ev); err != nil {
					return exit.Wrap(exit.CodeGeneral, fmt.Errorf("lyngbak API returned an invalid response: decode %s event: %w", event, err))
				}
				if err := fn(ev); err != nil {
					return err
				}
			}
			name, data = "", nil
		case strings.HasPrefix(line, ":"):
		default:
			field, value, _ := strings.Cut(line, ":")
			value = strings.TrimPrefix(value, " ")
			switch field {
			case "event":
				name = value
			case "data":
				data = append(data, value)
			}
		}
	}
	// At EOF an event not terminated by a blank line is incomplete and
	// dropped, as the SSE spec requires.
	rerr := sc.Err()
	switch {
	case rerr == nil:
		return nil
	case ctx.Err() != nil:
		return classifyTransportError(ctx, rerr, 0)
	case idle.Load():
		return idleErr()
	case errors.Is(rerr, bufio.ErrTooLong):
		return exit.New(exit.CodeGeneral, fmt.Sprintf("lyngbak API returned an invalid response: %s line longer than 1 MiB", what))
	}
	return exit.Wrap(exit.CodeNetwork, fmt.Errorf("%s stream interrupted: %w", what, rerr))
}
