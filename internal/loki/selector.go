// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package loki

import (
	"fmt"
	"regexp"
	"strings"
)

// AppSelector builds the LogQL stream selector for an app's runtime logs.
// With process == "" it matches every process of the app
// (`{service_name=~"<app>-.+"}`); with a process it matches exactly one
// (`{service_name="<app>-<process>"}`). Loki anchors `=~` matchers, so the
// regex form only matches values of the form "<app>-<something>".
func AppSelector(appName, process string) string {
	if process == "" {
		return fmt.Sprintf(`{service_name=~"%s-.+"}`, regexp.QuoteMeta(appName))
	}
	return fmt.Sprintf(`{service_name="%s-%s"}`, appName, process)
}

// stripCRIPrefix removes the Kubernetes CRI container-log envelope
// ("<timestamp> stdout|stderr F|P <message>") so the user sees just the
// app's own line. Lines that don't match the envelope are returned
// unchanged (e.g. already-parsed or non-container logs).
func stripCRIPrefix(line string) string {
	f := strings.SplitN(line, " ", 4)
	if len(f) == 4 && (f[1] == "stdout" || f[1] == "stderr") && (f[2] == "F" || f[2] == "P") {
		return f[3]
	}
	return line
}

// procInstance derives the display fields for a log line from its stream
// labels: the process type (service_name with the "<app>-" prefix stripped,
// e.g. "shop-dev-x1y2z-web" → "web") and a short instance id (the last
// "-"-segment of the pod name, e.g. "...-6977b676b4-tgwdl" → "tgwdl").
// Falls back to the raw service_name / pod when parsing doesn't apply.
func procInstance(serviceName, pod, appName string) (proc, instance string) {
	proc = serviceName
	if appName != "" {
		if stripped := strings.TrimPrefix(serviceName, appName+"-"); stripped != "" && stripped != serviceName {
			proc = stripped
		}
	}
	instance = pod
	if pod != "" {
		if i := strings.LastIndex(pod, "-"); i >= 0 && i < len(pod)-1 {
			instance = pod[i+1:]
		}
	}
	return proc, instance
}
