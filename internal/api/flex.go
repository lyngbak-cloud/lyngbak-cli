// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// FlexString decodes a JSON string, number, boolean or null into a string,
// for fields the server fills from loosely typed sources. null is "".
type FlexString string

func (f *FlexString) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	switch {
	case string(b) == "null":
		*f = ""
		return nil
	case len(b) > 0 && b[0] == '"':
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*f = FlexString(v)
		return nil
	case len(b) > 0 && (b[0] == '{' || b[0] == '['):
		return fmt.Errorf("not a string or number: %s", b)
	}
	*f = FlexString(b)
	return nil
}

// FlexInt decodes a JSON number or a numeric string, rounding a fraction to
// the nearest whole number. null and "" leave it unset (Valid false), so a
// blank value never fails the whole response. The server stores the probe
// timings as configuration values that come back JSON-parsed, so a value
// written as a string by an older client reads as one.
type FlexInt struct {
	Value int
	Valid bool
}

func (f *FlexInt) UnmarshalJSON(b []byte) error {
	s := string(bytes.TrimSpace(b))
	if s == "null" {
		*f = FlexInt{}
		return nil
	}
	if len(s) > 0 && s[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		s = string(bytes.TrimSpace([]byte(v)))
		if s == "" {
			*f = FlexInt{}
			return nil
		}
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || math.Abs(n) > math.MaxInt32 {
		return fmt.Errorf("not a number: %s", b)
	}
	*f = FlexInt{Value: int(math.Round(n)), Valid: true}
	return nil
}

// MarshalJSON writes the number, or null when unset.
func (f FlexInt) MarshalJSON() ([]byte, error) {
	if !f.Valid {
		return []byte("null"), nil
	}
	return []byte(strconv.Itoa(f.Value)), nil
}

// FlexFloat decodes a JSON number or a numeric string (Rails renders a
// decimal column as a string). null and "" leave it unset (Valid false).
type FlexFloat struct {
	Value float64
	Valid bool
}

func (f *FlexFloat) UnmarshalJSON(b []byte) error {
	s := string(bytes.TrimSpace(b))
	if s == "null" {
		*f = FlexFloat{}
		return nil
	}
	if len(s) > 0 && s[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		s = strings.TrimSpace(v)
		if s == "" {
			*f = FlexFloat{}
			return nil
		}
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return fmt.Errorf("not a number: %s", b)
	}
	*f = FlexFloat{Value: n, Valid: true}
	return nil
}

// MarshalJSON writes the number, or null when unset.
func (f FlexFloat) MarshalJSON() ([]byte, error) {
	if !f.Valid {
		return []byte("null"), nil
	}
	return json.Marshal(f.Value)
}
