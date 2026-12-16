// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

// Package output owns the CLI's tabular and JSON rendering: one Table
// type with left-aligned columns, header in caps, and no row borders.
package output

import (
	"io"
	"strings"

	"github.com/olekukonko/tablewriter"
	"github.com/olekukonko/tablewriter/tw"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/ui"
)

// Table is a thin wrapper over olekukonko/tablewriter that locks the
// project's standard list-style settings.
type Table struct {
	headers []string
	rows    [][]string
}

// NewTable constructs an empty Table with the given column headers.
// Header text is rendered in caps in Render.
func NewTable(headers []string) *Table {
	return &Table{headers: headers}
}

// Row appends one row. The number of cells should match the number of
// headers; extra cells are ignored, missing cells are padded as empty.
func (t *Table) Row(cells ...string) {
	row := make([]string, len(t.headers))
	for i := range row {
		if i < len(cells) {
			row[i] = cells[i]
		}
	}
	t.rows = append(t.rows, row)
}

// Render writes the table to w. The style is fixed: header in caps,
// left-aligned columns, no borders. Returns an error from the
// underlying writer if any.
func (t *Table) Render(w io.Writer) error {
	headers := make([]string, len(t.headers))
	status := make([]bool, len(t.headers))
	for i, h := range t.headers {
		headers[i] = ui.AccentBold(w, strings.ToUpper(h))
		switch strings.ToLower(strings.TrimSpace(h)) {
		case "status", "state":
			status[i] = true
		}
	}
	table := tablewriter.NewTable(w,
		tablewriter.WithHeaderAutoFormat(tw.Off),
		tablewriter.WithHeader(headers),
	)
	for _, row := range t.rows {
		r := append([]string(nil), row...)
		for i := range r {
			if status[i] {
				r[i] = ui.Status(w, r[i])
			}
		}
		if err := table.Append(r); err != nil {
			return err
		}
	}
	return table.Render()
}
