// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package ui

import (
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	markTail  = "M43.5 121.6 C45 111 45 98 45 87 Q45 84 42 84 C36 84 27 77 23 65 Q22 62 25.5 62 C34 62.5 44 66 48.5 71.5 Q50 74 51.5 71.5 C56 66 66 62 74.5 62 Q78 62 77 65 C73 77 64 84 58 84 Q55 84 55 87 C55 99 57 112 60.5 121.4 Q61.6 124.6 58.4 124.2 C54.6 123.7 50.6 123 47 122.2 Q43.2 121.6 43.5 121.6 Z"
	markBack  = "M103.5 124.9 Q95.5 125.8 100.5 121 C108 113.5 116 107.5 124 103 C126.5 101.5 127.6 98 128.6 94 Q129.8 89.6 133.6 92 C138 94.8 141 96 146 94 C152 91.6 160 90 168 90 C196 90 219 100 221.6 114.6 Q222 120 217.6 119.2 C203 116.4 188 114 174.4 114 C150.5 114 127 122 103.5 124.9 Z"
	markWater = "M14 128.7 C38 132.5 62 139.4 86 139.4 C131 139.4 131 127.6 176 127.6 C196 127.6 213 131.4 230 135 A6.6 6.6 0 0 1 230 148.2 C213 144.6 196 140.8 176 140.8 C131 140.8 131 152.6 86 152.6 C62 152.6 38 145.7 14 141.9 A6.6 6.6 0 0 1 14 128.7 Z"

	markPivotX = 52.0
	markPivotY = 123.0

	markX0   = 3.0
	markY0   = 57.0
	markW    = 238.0
	markCols = 44
	markRows = 9

	markFPS = 30
)

type point struct{ x, y float64 }

type markKey struct {
	at    float64
	angle float64
}

var markWag = []markKey{{0, 0}, {0.24, -9}, {0.54, 7}, {0.84, -5}, {1.14, 3}, {1.38, 0}}

func Mark(w io.Writer) {
	if !Enabled(w) {
		return
	}
	tail, back, water := parsePath(markTail), parsePath(markBack), parsePath(markWater)
	var frames [][]string
	last := markWag[len(markWag)-1].at
	for i := 0; float64(i)/markFPS <= last; i++ {
		frames = append(frames, renderMark(rotate(tail, wagAngle(float64(i)/markFPS)), back, water))
	}
	frames = append(frames, renderMark(tail, back, water))
	for i, f := range frames {
		if i > 0 {
			fmt.Fprintf(w, "\x1b[%dA", len(f))
			time.Sleep(time.Second / markFPS)
		}
		for _, line := range f {
			fmt.Fprintf(w, "\r\x1b[K%s\n", Accent(w, line))
		}
	}
}

func wagAngle(t float64) float64 {
	for i := 1; i < len(markWag); i++ {
		a, b := markWag[i-1], markWag[i]
		if t <= b.at {
			p := (t - a.at) / (b.at - a.at)
			p = p * p * (3 - 2*p)
			return a.angle + (b.angle-a.angle)*p
		}
	}
	return 0
}

func rotate(poly []point, deg float64) []point {
	r := deg * math.Pi / 180
	sin, cos := math.Sin(r), math.Cos(r)
	out := make([]point, len(poly))
	for i, p := range poly {
		x, y := p.x-markPivotX, p.y-markPivotY
		out[i] = point{markPivotX + x*cos - y*sin, markPivotY + x*sin + y*cos}
	}
	return out
}

func renderMark(shapes ...[]point) []string {
	unit := markW / float64(markCols*2)
	lines := make([]string, markRows)
	for row := 0; row < markRows; row++ {
		var b strings.Builder
		for col := 0; col < markCols; col++ {
			var bits rune
			for dy := 0; dy < 4; dy++ {
				for dx := 0; dx < 2; dx++ {
					x := markX0 + (float64(col*2+dx)+0.5)*unit
					y := markY0 + (float64(row*4+dy)+0.5)*unit
					for _, s := range shapes {
						if inside(s, x, y) {
							bits |= brailleBit(dx, dy)
							break
						}
					}
				}
			}
			if bits == 0 {
				b.WriteRune(' ')
			} else {
				b.WriteRune(0x2800 + bits)
			}
		}
		lines[row] = strings.TrimRightFunc(b.String(), unicode.IsSpace)
	}
	return lines
}

func brailleBit(dx, dy int) rune {
	if dy == 3 {
		return [2]rune{0x40, 0x80}[dx]
	}
	return rune(1) << (dy + 3*dx)
}

func inside(poly []point, x, y float64) bool {
	in := false
	for i, j := 0, len(poly)-1; i < len(poly); j, i = i, i+1 {
		a, b := poly[i], poly[j]
		if (a.y > y) != (b.y > y) && x < (b.x-a.x)*(y-a.y)/(b.y-a.y)+a.x {
			in = !in
		}
	}
	return in
}

func parsePath(d string) []point {
	toks := tokenize(d)
	var pts []point
	var cur point
	num := func(i int) float64 {
		v, _ := strconv.ParseFloat(toks[i], 64)
		return v
	}
	for i := 0; i < len(toks); {
		cmd := toks[i]
		i++
		switch cmd {
		case "M":
			cur = point{num(i), num(i + 1)}
			pts = append(pts, cur)
			i += 2
		case "C":
			p1, p2, p3 := point{num(i), num(i + 1)}, point{num(i + 2), num(i + 3)}, point{num(i + 4), num(i + 5)}
			for k := 1; k <= 16; k++ {
				t := float64(k) / 16
				u := 1 - t
				pts = append(pts, point{
					u*u*u*cur.x + 3*u*u*t*p1.x + 3*u*t*t*p2.x + t*t*t*p3.x,
					u*u*u*cur.y + 3*u*u*t*p1.y + 3*u*t*t*p2.y + t*t*t*p3.y,
				})
			}
			cur = p3
			i += 6
		case "Q":
			p1, p2 := point{num(i), num(i + 1)}, point{num(i + 2), num(i + 3)}
			for k := 1; k <= 12; k++ {
				t := float64(k) / 12
				u := 1 - t
				pts = append(pts, point{u*u*cur.x + 2*u*t*p1.x + t*t*p2.x, u*u*cur.y + 2*u*t*p1.y + t*t*p2.y})
			}
			cur = p2
			i += 4
		case "A":
			end := point{num(i + 5), num(i + 6)}
			pts = append(pts, arc(cur, end, num(i), num(i+4) != 0)...)
			cur = end
			i += 7
		case "Z":
		}
	}
	return pts
}

func arc(from, to point, r float64, sweep bool) []point {
	mx, my := (from.x+to.x)/2, (from.y+to.y)/2
	dx, dy := to.x-from.x, to.y-from.y
	half := math.Hypot(dx, dy) / 2
	r = math.Max(r, half)
	h := math.Sqrt(r*r - half*half)
	nx, ny := -dy/(2*half), dx/(2*half)
	if !sweep {
		nx, ny = -nx, -ny
	}
	cx, cy := mx+nx*h, my+ny*h
	a0 := math.Atan2(from.y-cy, from.x-cx)
	a1 := math.Atan2(to.y-cy, to.x-cx)
	delta := a1 - a0
	if sweep && delta < 0 {
		delta += 2 * math.Pi
	}
	if !sweep && delta > 0 {
		delta -= 2 * math.Pi
	}
	var pts []point
	for k := 1; k <= 12; k++ {
		a := a0 + delta*float64(k)/12
		pts = append(pts, point{cx + r*math.Cos(a), cy + r*math.Sin(a)})
	}
	return pts
}

func tokenize(d string) []string {
	var toks []string
	var b strings.Builder
	flush := func() {
		if b.Len() > 0 {
			toks = append(toks, b.String())
			b.Reset()
		}
	}
	for _, c := range d {
		switch {
		case unicode.IsLetter(c):
			flush()
			toks = append(toks, string(c))
		case c == ' ' || c == ',':
			flush()
		case c == '-' && b.Len() > 0:
			flush()
			b.WriteRune(c)
		default:
			b.WriteRune(c)
		}
	}
	flush()
	return toks
}
