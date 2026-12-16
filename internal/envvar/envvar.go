// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package envvar

import (
	"os"
	"strings"
)

func Lookup(name string) (value, from string) {
	return strings.TrimSpace(os.Getenv(name)), name
}

func Get(name string) string {
	v, _ := Lookup(name)
	return v
}

func Name(name string) string {
	_, from := Lookup(name)
	return from
}
