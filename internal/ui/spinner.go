// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package ui

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

const (
	spinnerInterval = 50 * time.Millisecond
	wagLoop         = 3 * time.Second

	tailCols = 3
	tailRows = 2
	tailUnit = 66.0 / (tailRows * 4)
	tailX0   = 50.0 - tailCols*tailUnit
	tailY0   = 59.0
)

var tailShape = parsePath(markTail)

type Spinner struct {
	w      io.Writer
	msg    string
	hint   string
	active bool
	mu     sync.Mutex
	quit   chan struct{}
	done   chan struct{}
	start  time.Time
	frame  [tailRows]string
	drawn  bool
	ended  bool
}

func StartSpinner(w io.Writer, msg, hint string) *Spinner {
	s := &Spinner{w: w, msg: msg, hint: hint}
	if !Enabled(w) {
		if hint != "" {
			msg += " (" + hint + ")"
		}
		fmt.Fprintln(w, msg)
		return s
	}
	s.active = true
	s.start = time.Now()
	s.quit = make(chan struct{})
	s.done = make(chan struct{})
	s.draw()
	go s.loop()
	return s
}

func (s *Spinner) loop() {
	defer close(s.done)
	t := time.NewTicker(spinnerInterval)
	defer t.Stop()
	for {
		select {
		case <-s.quit:
			return
		case <-t.C:
			s.mu.Lock()
			if f := tailFrame(time.Since(s.start)); f != s.frame {
				s.draw()
			}
			s.mu.Unlock()
		}
	}
}

func (s *Spinner) draw() {
	s.frame = tailFrame(time.Since(s.start))
	var b strings.Builder
	if s.drawn {
		fmt.Fprintf(&b, "\x1b[%dA", tailRows-1)
	}
	for i, row := range s.frame {
		b.WriteString("\r\x1b[K" + Accent(s.w, row))
		if i < tailRows-1 {
			b.WriteString("\n")
		}
	}
	b.WriteString(" " + s.msg)
	if s.hint != "" {
		b.WriteString(" " + Dim(s.w, s.hint))
	}
	fmt.Fprint(s.w, b.String())
	s.drawn = true
}

func (s *Spinner) clear() {
	if !s.drawn {
		return
	}
	fmt.Fprint(s.w, "\r\x1b[K"+strings.Repeat("\x1b[1A\r\x1b[K", tailRows-1))
	s.drawn = false
}

func tailFrame(elapsed time.Duration) [tailRows]string {
	angle := wagAngle((elapsed % wagLoop).Seconds())
	poly := rotate(tailShape, angle)
	var rows [tailRows]string
	for row := range rows {
		var b strings.Builder
		for col := 0; col < tailCols; col++ {
			var bits rune
			for dy := 0; dy < 4; dy++ {
				for dx := 0; dx < 2; dx++ {
					hits := 0
					for sy := 0; sy < 4; sy++ {
						for sx := 0; sx < 4; sx++ {
							x := tailX0 + (float64(col*2+dx)+(float64(sx)+0.5)/4)*tailUnit
							y := tailY0 + (float64(row*4+dy)+(float64(sy)+0.5)/4)*tailUnit
							if inside(poly, x, y) {
								hits++
							}
						}
					}
					if hits >= 6 {
						bits |= brailleBit(dx, dy)
					}
				}
			}
			b.WriteRune(0x2800 + bits)
		}
		rows[row] = b.String()
	}
	return rows
}

func (s *Spinner) Println(line string) {
	if !s.active {
		fmt.Fprintln(s.w, line)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended {
		fmt.Fprintln(s.w, line)
		return
	}
	s.clear()
	fmt.Fprintln(s.w, line)
	s.draw()
}

func (s *Spinner) end(result string) {
	if !s.active {
		return
	}
	s.mu.Lock()
	if s.ended {
		s.mu.Unlock()
		return
	}
	s.ended = true
	s.mu.Unlock()
	close(s.quit)
	<-s.done
	s.clear()
	if result == "" {
		fmt.Fprintln(s.w, s.msg)
		return
	}
	fmt.Fprintf(s.w, "%s %s\n", s.msg, result)
}

func (s *Spinner) Done() { s.end(Green(s.w, "done")) }

func (s *Spinner) Fail() { s.end(Red(s.w, "failed")) }

func (s *Spinner) Stop() { s.end("") }
