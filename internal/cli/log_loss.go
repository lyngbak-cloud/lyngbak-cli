// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
)

const logReadLimit = 50

type logLoss struct{ lost, unsure, unread, notes []string }

func (l logLoss) any() bool { return len(l.lost)+len(l.unsure)+len(l.unread) > 0 }

func (l logLoss) items() []string {
	var items []string
	add := func(title string, names []string) {
		if len(names) == 0 {
			return
		}
		items = append(items, title)
		for _, name := range names {
			items = append(items, "  "+name)
		}
	}
	add("Warning: new logs of these would then be kept nowhere:", l.lost)
	add("Could not tell whether new logs of these would still be kept anywhere:", l.unsure)
	for _, reason := range l.unread {
		items = append(items, "Could not tell everything: "+reason)
	}
	if l.any() {
		items = append(items, l.notes...)
	}
	return items
}

type logReader struct {
	loss    *logLoss
	reads   int
	stopped error
}

func (r *logReader) read(what string, get func() error) error {
	if r.stopped != nil {
		return r.stopped
	}
	if r.reads == logReadLimit {
		r.stopped = fmt.Errorf("the check stops after %d requests, to leave room for the change itself", logReadLimit)
		r.loss.unread = append(r.loss.unread, r.stopped.Error())
		return r.stopped
	}
	r.reads++
	err := get()
	if err == nil {
		return nil
	}
	if api.StatusCode(err) == http.StatusTooManyRequests {
		r.stopped = err
	}
	if reason := what + " could not be read: " + err.Error(); !slices.Contains(r.loss.unread, reason) {
		r.loss.unread = append(r.loss.unread, reason)
	}
	return err
}

func findLogLoss(ctx context.Context, client *api.Client, before, after logView, everywhere bool) logLoss {
	var loss logLoss
	atRisk := func(row api.LogRoutingRow) bool {
		value, _ := after.result(row, api.LogStorageColumn)
		return row.Level != "workspace" && row.Level != "project" && value != "on"
	}
	if !slices.ContainsFunc(after.rows, atRisk) {
		return loss
	}
	services := slices.ContainsFunc(after.rows, func(r api.LogRoutingRow) bool { return r.Level == "service" && atRisk(r) })
	facts := readLogFacts(ctx, client, services, &loss)
	for _, row := range after.rows {
		if !atRisk(row) {
			continue
		}
		sources := after.sourcesOf(row, facts)
		if !slices.ContainsFunc(sources, func(s logSource) bool { return logAnswerChanges(before, after, s) }) {
			continue
		}
		var lost, unsure []string
		anyKept := false
		for _, s := range sources {
			was, is := before.keeps(s.row, s.name, facts), after.keeps(s.row, s.name, facts)
			anyKept = anyKept || is != keptNo
			switch {
			case is == keptNo && was != keptNo:
				lost = append(lost, s.name)
			case is == keptUnknown && was == keptYes:
				unsure = append(unsure, s.name)
			}
		}
		if app := facts.apps[strings.ToLower(row.UUID)]; app.Name != "" {
			row.Name = app.Name
		}
		name := after.label(row)
		if len(lost) > 0 {
			if anyKept {
				loss.lost = append(loss.lost, name+": "+strings.Join(lost, " and ")+" lines")
			} else {
				loss.lost = append(loss.lost, name)
			}
		}
		if len(unsure) > 0 {
			loss.unsure = append(loss.unsure, name)
		}
	}
	if slices.ContainsFunc(before.receivers, func(r api.LogReceiver) bool { return r.Enabled == nil }) {
		note := "This sign-in or token sees only the names of the receivers, not what they take."
		if everywhere {
			note = "This sign-in or token sees only some projects and only the names of the receivers, so other apps may be affected too."
		}
		loss.notes = append(loss.notes, note)
	}
	return loss
}

func logAnswerChanges(before, after logView, s logSource) bool {
	was, _ := before.result(s.row, api.LogStorageColumn)
	is, _ := after.result(s.row, api.LogStorageColumn)
	return was != is || !slices.EqualFunc(before.takers(s.row, s.name), after.takers(s.row, s.name), func(a, b api.LogReceiver) bool {
		return a.UUID == b.UUID && logDestination(a) == logDestination(b)
	})
}

func readLogFacts(ctx context.Context, client *api.Client, services bool, loss *logLoss) logFacts {
	facts := logFacts{apps: map[string]api.LogWorkload{}, regions: map[string]string{}, crons: map[string]bool{}}
	reader := &logReader{loss: loss}
	var apps []api.LogWorkload
	_ = reader.read("the apps", func() (err error) {
		apps, err = client.ListLogWorkloads(ctx)
		return err
	})
	for _, a := range apps {
		id := strings.ToLower(a.UUID)
		facts.apps[id] = a
		if a.Region != nil {
			facts.regions[id] = a.Region.Code
		}
	}
	if services {
		var list []api.Service
		_ = reader.read("the services", func() (err error) {
			list, err = client.ListServices(ctx)
			return err
		})
		for _, s := range list {
			facts.crons[strings.ToLower(s.UUID)] = s.ServiceType == "cronjob"
		}
	}

	stacks := sync.OnceValues(func() (map[string][]string, error) { return readLogStacks(ctx, client, reader) })
	facts.stackOf = func(uuid string) ([]string, error) {
		members, err := stacks()
		if stack, ok := members[uuid]; ok {
			return stack, nil
		}
		return nil, err
	}
	type answer struct {
		names []string
		err   error
	}
	read := map[string]answer{}
	facts.domains = func(uuid string) ([]string, error) {
		a, ok := read[uuid]
		if !ok {
			var domains []api.Domain
			a.err = reader.read("the domains of an app", func() (err error) {
				domains, err = client.ListDomains(ctx, uuid)
				return err
			})
			for _, domain := range domains {
				a.names = append(a.names, domain.Name)
			}
			read[uuid] = a
		}
		return a.names, a.err
	}
	return facts
}

func readLogStacks(ctx context.Context, client *api.Client, reader *logReader) (map[string][]string, error) {
	var list []api.Stack
	if err := reader.read("the stacks", func() (err error) {
		list, err = client.ListStacks(ctx)
		return err
	}); err != nil {
		return nil, err
	}
	members := map[string][]string{}
	for _, listed := range list {
		var stack *api.Stack
		if err := reader.read("the stacks", func() (err error) {
			stack, err = client.GetStack(ctx, listed.UUID)
			return err
		}); err != nil {
			return members, err
		}
		var items []string
		for _, item := range stack.Services {
			if item.ItemUUID != "" {
				items = append(items, strings.ToLower(item.ItemUUID))
			}
		}
		for _, item := range items {
			members[item] = items
		}
	}
	return members, nil
}

func (v logView) label(row api.LogRoutingRow) string {
	name := fmt.Sprintf("%s %q", logLevelNoun(row.Level), row.Name)
	if project, ok := v.row("project", deref(row.ProjectUUID)); ok {
		name += " (project " + project.Name + ")"
	}
	return name
}
