// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"unicode"
	"unicode/utf16"
)

type Reported[T any] struct {
	Value *T
	raw   json.RawMessage
}

func (r *Reported[T]) UnmarshalJSON(b []byte) error {
	r.raw = bytes.Clone(b)
	return json.Unmarshal(b, &r.Value)
}

func (r Reported[T]) MarshalJSON() ([]byte, error) {
	if r.raw == nil {
		return []byte("null"), nil
	}
	var out bytes.Buffer
	for _, c := range string(r.raw) {
		if c < 0x7f || !unicode.In(c, unicode.Cc, unicode.Cf) {
			out.WriteRune(c)
			continue
		}
		for _, unit := range utf16.Encode([]rune{c}) {
			fmt.Fprintf(&out, "\\u%04x", unit)
		}
	}
	return out.Bytes(), nil
}

func (r Reported[T]) IsZero() bool { return r.raw == nil }

type LogReceiverDelivery struct {
	Region             string                `json:"region"`
	State              string                `json:"state"`
	FailingSince       string                `json:"failing_since"`
	LastDeliveryAt     string                `json:"last_delivery_at"`
	LastError          *LogReceiverError     `json:"last_error"`
	BacklogBytes       int64                 `json:"backlog_bytes"`
	BacklogOldestAt    string                `json:"backlog_oldest_at"`
	FirstLinesExpireAt string                `json:"first_lines_expire_at"`
	ReportedAt         string                `json:"reported_at"`
	Last24Hours        LogReceiverLines      `json:"last_24_hours"`
	Regions            []LogReceiverDelivery `json:"regions"`
}

type LogReceiverLines struct {
	Delivered int64 `json:"delivered"`
	Refused   int64 `json:"refused"`
	Expired   int64 `json:"expired"`
	OverLimit int64 `json:"over_limit"`
}

type LogReceiverError struct {
	Class   string `json:"class"`
	Status  *int   `json:"status"`
	Message string `json:"message"`
	At      string `json:"at"`
}

type LogReceiverTestResult struct {
	State    string                  `json:"state"`
	SentAt   string                  `json:"sent_at"`
	Outdated bool                    `json:"outdated"`
	Regions  []LogReceiverTestRegion `json:"regions"`
}

type LogReceiverTestRegion struct {
	Region string            `json:"region"`
	State  string            `json:"state"`
	Error  *LogReceiverError `json:"error"`
}
