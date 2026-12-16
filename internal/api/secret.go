// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"fmt"
	"io"
	"strconv"
)

type Secret string

const maskedSecret = "••••"

func (s Secret) String() string {
	if s == "" {
		return ""
	}
	return maskedSecret
}

func (s Secret) GoString() string { return strconv.Quote(s.String()) }

func (s Secret) Format(f fmt.State, verb rune) {
	switch {
	case verb == 'q', verb == 'v' && f.Flag('#'):
		_, _ = io.WriteString(f, strconv.Quote(s.String()))
	default:
		_, _ = io.WriteString(f, s.String())
	}
}

func (s Secret) Reveal() string { return string(s) }
