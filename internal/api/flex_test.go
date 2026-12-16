// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package api

import (
	"encoding/json"
	"testing"
)

func TestFlexIntDecodes(t *testing.T) {
	cases := []struct {
		in   string
		want FlexInt
	}{
		{`30`, FlexInt{30, true}},
		{`"30"`, FlexInt{30, true}},
		{`" 7 "`, FlexInt{7, true}},
		{`0`, FlexInt{0, true}},
		{`30.0`, FlexInt{30, true}},
		{`2.6`, FlexInt{3, true}},
		{`"10.4"`, FlexInt{10, true}},
		{`-1`, FlexInt{-1, true}},
		{`null`, FlexInt{}},
		{`""`, FlexInt{}},
		{`"  "`, FlexInt{}},
	}
	for _, tc := range cases {
		var v struct {
			N FlexInt `json:"n"`
		}
		if err := json.Unmarshal([]byte(`{"n":`+tc.in+`}`), &v); err != nil {
			t.Errorf("%s: %v", tc.in, err)
			continue
		}
		if v.N != tc.want {
			t.Errorf("%s = %+v, want %+v", tc.in, v.N, tc.want)
		}
	}
}

func TestFlexIntAbsentIsUnset(t *testing.T) {
	var v struct {
		N FlexInt `json:"n"`
	}
	if err := json.Unmarshal([]byte(`{}`), &v); err != nil || v.N.Valid {
		t.Errorf("absent = %+v, %v", v.N, err)
	}
}

func TestFlexIntRefusesNonNumbers(t *testing.T) {
	for _, in := range []string{`"abc"`, `true`, `{}`, `[]`, `"1e999"`} {
		var n FlexInt
		if err := json.Unmarshal([]byte(in), &n); err == nil {
			t.Errorf("%s decoded to %+v, want an error", in, n)
		}
	}
}

func TestFlexStringDecodes(t *testing.T) {
	cases := []struct{ in, want string }{
		{`"5432"`, "5432"},
		{`5432`, "5432"},
		{`1.5`, "1.5"},
		{`true`, "true"},
		{`null`, ""},
		{`""`, ""},
	}
	for _, tc := range cases {
		var s FlexString
		if err := json.Unmarshal([]byte(tc.in), &s); err != nil {
			t.Errorf("%s: %v", tc.in, err)
			continue
		}
		if string(s) != tc.want {
			t.Errorf("%s = %q, want %q", tc.in, s, tc.want)
		}
	}
	for _, in := range []string{`{}`, `[1]`} {
		var s FlexString
		if err := json.Unmarshal([]byte(in), &s); err == nil {
			t.Errorf("%s decoded to %q, want an error", in, s)
		}
	}
}

func TestHealthChecksSurviveBlankTimings(t *testing.T) {
	var hc HealthChecks
	body := `{"liveness_probe_enabled":true,"liveness_probe_initial_delay_seconds":"","liveness_probe_timeout_seconds":12.0,"liveness_probe_period_seconds":null}`
	if err := json.Unmarshal([]byte(body), &hc); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if hc.LivenessProbeInitialDelaySeconds.Valid || hc.LivenessProbeTimeoutSeconds != (FlexInt{12, true}) || hc.LivenessProbePeriodSeconds.Valid {
		t.Errorf("health checks = %+v", hc)
	}
}

func TestFlexFloat(t *testing.T) {
	for in, want := range map[string]FlexFloat{
		`1.5`: {1.5, true}, `"2.0"`: {2, true}, `null`: {}, `""`: {}, `3`: {3, true},
	} {
		var f FlexFloat
		if err := json.Unmarshal([]byte(in), &f); err != nil || f != want {
			t.Errorf("%s → %+v, %v; want %+v", in, f, err, want)
		}
	}
	var f FlexFloat
	if err := json.Unmarshal([]byte(`"abc"`), &f); err == nil {
		t.Error("non-numeric string decoded")
	}
}

func TestFlexNumbersEncodeAsNumbers(t *testing.T) {
	v := struct {
		A FlexInt   `json:"a"`
		B FlexInt   `json:"b"`
		C FlexFloat `json:"c"`
		D FlexFloat `json:"d"`
	}{A: FlexInt{Value: 10, Valid: true}, C: FlexFloat{Value: 0.5, Valid: true}}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"a":10,"b":null,"c":0.5,"d":null}` {
		t.Errorf("encoded %s", b)
	}
}
