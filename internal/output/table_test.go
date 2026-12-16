// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package output

import (
	"bytes"
	"strings"
	"testing"
)

func TestTableRendersHeaderInUpperCase(t *testing.T) {
	tbl := NewTable([]string{"name", "status", "region"})
	tbl.Row("foo", "running", "eu-east-1")

	var buf bytes.Buffer
	if err := tbl.Render(&buf); err != nil {
		t.Fatalf("Render: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "NAME") || !strings.Contains(out, "STATUS") || !strings.Contains(out, "REGION") {
		t.Errorf("headers not upper-cased in output:\n%s", out)
	}
	if !strings.Contains(out, "foo") || !strings.Contains(out, "running") || !strings.Contains(out, "eu-east-1") {
		t.Errorf("row cells missing from output:\n%s", out)
	}
}

func TestTableKeepsDigitsInHeaderWords(t *testing.T) {
	tbl := NewTable([]string{"ipv4", "ipv6", "last attempt"})
	tbl.Row("10.0.0.0/16", "-", "now")
	var buf bytes.Buffer
	if err := tbl.Render(&buf); err != nil {
		t.Fatalf("Render: %v", err)
	}
	header := strings.Fields(buf.String())
	if got := strings.Join(header, " "); !strings.Contains(got, "IPV4") || !strings.Contains(got, "IPV6") || !strings.Contains(got, "LAST ATTEMPT") || strings.Contains(got, "IPV 4") {
		t.Errorf("header = %q", got)
	}
}

func TestTableHandlesZeroRows(t *testing.T) {
	tbl := NewTable([]string{"name", "status"})

	var buf bytes.Buffer
	if err := tbl.Render(&buf); err != nil {
		t.Fatalf("Render: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "NAME") || !strings.Contains(out, "STATUS") {
		t.Errorf("zero-row table should still render headers:\n%s", out)
	}
}

func TestTableHandlesMissingCells(t *testing.T) {
	tbl := NewTable([]string{"a", "b", "c"})
	tbl.Row("x")

	var buf bytes.Buffer
	if err := tbl.Render(&buf); err != nil {
		t.Fatalf("Render: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "x") {
		t.Errorf("partial row should still include the provided cell:\n%s", out)
	}
}

func TestTableHandlesManyRows(t *testing.T) {
	tbl := NewTable([]string{"n"})
	for i := 0; i < 20; i++ {
		tbl.Row("row")
	}
	var buf bytes.Buffer
	if err := tbl.Render(&buf); err != nil {
		t.Fatalf("Render: %v", err)
	}
	if strings.Count(buf.String(), "row") != 20 {
		t.Errorf("expected 20 'row' cells, got %d", strings.Count(buf.String(), "row"))
	}
}
