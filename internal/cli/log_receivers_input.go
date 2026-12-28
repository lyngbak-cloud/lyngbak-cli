// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/ui"
)

const logSourcesHelp = "Sources (--sources, comma-separated or repeated, or \"all\"):\n" +
	"  app, worker, cron, http, lifecycle, platform, database\n" +
	"A new receiver takes all of them except database."

const logCredentialsHelp = "Credentials (--auth) are never flags. They are read from --credentials-file\n" +
	"FILE, or - for stdin, with one field=value line each; else from the\n" +
	"environment; else asked for on a terminal.\n" +
	"  basic    username, password\n" +
	"  api_key  api_key\n" +
	"  aws      access_key_id, secret_access_key, region, service (es or aoss)\n" +
	"The variables are the field names after LYNGBAK_LOG_RECEIVER_, such as\n" +
	"$LYNGBAK_LOG_RECEIVER_PASSWORD."

const logCredentialEnvPrefix = "LYNGBAK_LOG_RECEIVER_"

type logReceiverFlags struct {
	endpoint, targetApp, targetScheme string
	targetPort                        int
	index, mode, pipeline, jsonField  string
	parseJSON, noParseJSON            bool
	sources                           []string
	auth, credentialsFile             string
	caFile, tlsName                   string
	noCA, noTLSName                   bool
}

func (f *logReceiverFlags) bind(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringVar(&f.endpoint, "endpoint", "", "Public https URL to send to")
	fl.StringVar(&f.targetApp, "target-app", "", "App of this workspace to send to instead (name or UUID)")
	fl.IntVar(&f.targetPort, "target-port", 0, "Port of --target-app")
	fl.StringVar(&f.targetScheme, "target-scheme", "", "http or https, for --target-app")
	fl.StringVar(&f.index, "index", "", "Index name; may hold {app}, {project} and {date}")
	fl.StringVar(&f.mode, "mode", "", "index or data_stream")
	fl.StringVar(&f.pipeline, "pipeline", "", "Ingest pipeline")
	fl.BoolVar(&f.parseJSON, "parse-json", false, "Put a line that is JSON under --json-field as fields")
	fl.StringVar(&f.jsonField, "json-field", "", "Field for --parse-json (json unless set)")
	fl.StringSliceVar(&f.sources, "sources", nil, "What to send, comma-separated, or all")
	fl.StringVar(&f.auth, "auth", "", "How it signs in: none, basic, api_key or aws")
	fl.StringVar(&f.credentialsFile, "credentials-file", "", "Read the credentials from FILE, or - for stdin")
	fl.StringVar(&f.caFile, "ca-file", "", "PEM certificates to trust, from FILE")
	fl.StringVar(&f.tlsName, "tls-name", "", "Name to expect in the certificate, when it is not the host")
}

type logReceiverInput struct {
	logReceiverFlags
	cmd *cobra.Command
	ca  string
}

func (in *logReceiverInput) changed(name string) bool { return in.cmd.Flags().Changed(name) }

func (in *logReceiverInput) any() bool {
	return slices.ContainsFunc([]string{"endpoint", "target-app", "target-port", "target-scheme", "index", "mode", "pipeline", "parse-json",
		"no-parse-json", "json-field", "sources", "auth", "credentials-file", "ca-file", "no-ca", "tls-name", "no-tls-name"}, in.changed)
}

func (f logReceiverFlags) parse(cmd *cobra.Command) (*logReceiverInput, error) {
	in := &logReceiverInput{logReceiverFlags: f, cmd: cmd}
	for _, pair := range [][2]string{{"endpoint", "target-app"}, {"endpoint", "target-port"}, {"endpoint", "target-scheme"}, {"ca-file", "no-ca"}, {"tls-name", "no-tls-name"}, {"parse-json", "no-parse-json"}} {
		if in.changed(pair[0]) && in.changed(pair[1]) {
			return nil, exit.New(exit.CodeUsage, fmt.Sprintf("--%s and --%s cannot be combined", pair[0], pair[1]))
		}
	}
	for _, name := range []string{"target-app", "index", "json-field", "auth", "credentials-file", "tls-name"} {
		if in.changed(name) && strings.TrimSpace(cmd.Flags().Lookup(name).Value.String()) == "" {
			return nil, exit.New(exit.CodeUsage, "--"+name+" cannot be empty")
		}
	}
	if in.changed("endpoint") {
		in.endpoint = strings.TrimSpace(f.endpoint)
		u, err := url.Parse(in.endpoint)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, exit.New(exit.CodeUsage, "invalid --endpoint; expected an https URL without a user name, password, query string or fragment")
		}
	}
	if in.changed("target-port") && (f.targetPort < 1 || f.targetPort > 65535) {
		return nil, exit.New(exit.CodeUsage, "invalid --target-port; use 1 to 65535")
	}
	in.targetScheme = strings.ToLower(strings.TrimSpace(f.targetScheme))
	if in.changed("target-scheme") && in.targetScheme != "http" && in.targetScheme != "https" {
		return nil, exit.New(exit.CodeUsage, "invalid --target-scheme; use http or https")
	}
	in.mode = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(f.mode)), "-", "_")
	if in.changed("mode") && in.mode != "index" && in.mode != "data_stream" {
		return nil, exit.New(exit.CodeUsage, "invalid --mode; use index or data_stream")
	}
	in.auth = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(f.auth)), "-", "_")
	if _, ok := api.LogReceiverAuthFields[in.auth]; in.changed("auth") && !ok {
		return nil, exit.New(exit.CodeUsage, "invalid --auth; use none, basic, api_key or aws")
	}
	if in.auth == "none" && f.credentialsFile != "" {
		return nil, exit.New(exit.CodeUsage, "--auth none takes no --credentials-file")
	}
	if in.changed("sources") {
		var err error
		if in.sources, err = parseLogSources(f.sources); err != nil {
			return nil, err
		}
	}
	if in.changed("ca-file") {
		pem, err := readInput("--ca-file", f.caFile, strings.NewReader(""), func(io.Reader) bool { return true })
		if err != nil {
			return nil, err
		}
		in.ca = pem
	}
	return in, nil
}

func parseLogSources(values []string) ([]string, error) {
	var sources []string
	all := false
	for _, v := range values {
		v = strings.ToLower(strings.TrimSpace(v))
		switch {
		case v == "":
		case v == "all":
			all = true
		case !slices.Contains(api.LogReceiverSources, v):
			return nil, exit.New(exit.CodeUsage, fmt.Sprintf("unknown source %q; choose from: %s, or all", v, strings.Join(api.LogReceiverSources, ", ")))
		case !slices.Contains(sources, v):
			sources = append(sources, v)
		}
	}
	if all {
		if len(sources) > 0 {
			return nil, exit.New(exit.CodeUsage, "--sources all cannot be combined with source names")
		}
		sources = slices.Clone(api.LogReceiverSources)
	}
	if len(sources) == 0 {
		return nil, exit.New(exit.CodeUsage, "--sources needs at least one source, or all")
	}
	slices.Sort(sources)
	return sources, nil
}

func (d logDeps) applyLogFlags(ctx context.Context, cmd *cobra.Command, client *api.Client, in *logReceiverInput, r api.LogReceiver, next *api.LogReceiver, req *api.LogReceiverRequest, names map[string]string) ([]string, error) {
	var changes []string
	note := func(what, from, to string) {
		changes = append(changes, fmt.Sprintf("%s %s → %s", what, dash(from), dash(to)))
	}

	toApp := in.changed("target-app") || in.changed("target-port") || in.changed("target-scheme")
	switch {
	case in.changed("endpoint") && in.endpoint != deref(r.Endpoint):
		req.Endpoint, next.Endpoint = api.SetTo(in.endpoint), &in.endpoint
		if deref(r.TargetAppUUID) != "" {
			req.TargetAppUUID, req.TargetPort, req.TargetScheme = api.SetNull[string](), api.SetNull[int](), api.SetNull[string]()
			next.TargetAppUUID, next.TargetPort, next.TargetScheme = nil, nil, nil
		}
	case toApp:
		if err := applyLogTarget(ctx, cmd, client, in, r, next, req, names); err != nil {
			return nil, err
		}
	}
	if from, to := logTarget(r, names), logTarget(*next, names); from != to {
		note("sends to", from, to)
	}

	if in.sources != nil {
		current := slices.Clone(r.Sources)
		slices.Sort(current)
		if !slices.Equal(current, in.sources) {
			req.Sources, next.Sources = in.sources, in.sources
			note("sources", strings.Join(current, ", "), strings.Join(in.sources, ", "))
		}
	}

	var old api.LogReceiverSettings
	if r.Settings != nil {
		old = *r.Settings
	}
	var settings api.LogReceiverSettingsRequest
	set := func(flag, what, from string, to *string, field **string) {
		if in.changed(flag) && *to != from {
			*field = to
			note(what, from, *to)
		}
	}
	set("index", "index", old.Index, &in.index, &settings.Index)
	set("mode", "mode", old.Mode, &in.mode, &settings.Mode)
	set("pipeline", "pipeline", old.Pipeline, &in.pipeline, &settings.Pipeline)
	set("json-field", "JSON field", old.JSONField, &in.jsonField, &settings.JSONField)
	if in.changed("parse-json") || in.noParseJSON {
		if on := in.parseJSON; on != old.ParseJSON {
			settings.ParseJSON = &on
			note("parse JSON", onOff(old.ParseJSON), onOff(on))
		}
	}
	if settings != (api.LogReceiverSettingsRequest{}) {
		req.Settings = &settings
	}

	if in.changed("ca-file") && in.ca != deref(r.CACertificate) {
		req.CACertificate, next.CACertificate = api.SetTo(in.ca), &in.ca
		changes = append(changes, "CA replaced")
	}
	if in.noCA && deref(r.CACertificate) != "" {
		req.CACertificate, next.CACertificate = api.SetNull[string](), nil
		changes = append(changes, "CA removed")
	}
	if in.changed("tls-name") && in.tlsName != deref(r.TLSServerName) {
		req.TLSServerName, next.TLSServerName = api.SetTo(in.tlsName), &in.tlsName
		note("TLS name", deref(r.TLSServerName), in.tlsName)
	}
	if in.noTLSName && deref(r.TLSServerName) != "" {
		req.TLSServerName, next.TLSServerName = api.SetNull[string](), nil
		note("TLS name", deref(r.TLSServerName), "")
	}
	return changes, nil
}

func applyLogTarget(ctx context.Context, cmd *cobra.Command, client *api.Client, in *logReceiverInput, r api.LogReceiver, next *api.LogReceiver, req *api.LogReceiverRequest, names map[string]string) error {
	wasApp := deref(r.TargetAppUUID) != ""
	if !wasApp {
		for _, flag := range []string{"target-app", "target-port", "target-scheme"} {
			if !in.changed(flag) {
				return exit.New(exit.CodeUsage, "sending to an app needs --target-app, --target-port and --target-scheme; --"+flag+" is missing")
			}
		}
	}
	if in.changed("target-app") {
		app, err := resolveApp(ctx, client, in.targetApp, "", client.Workspace(), cmd.ErrOrStderr())
		if err != nil {
			return err
		}
		if app.UUID == "" {
			return exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: app has no uuid")
		}
		names[strings.ToLower(app.UUID)] = app.Name
		if !strings.EqualFold(app.UUID, deref(r.TargetAppUUID)) {
			req.TargetAppUUID, next.TargetAppUUID = api.SetTo(app.UUID), &app.UUID
		}
	}
	if in.changed("target-port") && (r.TargetPort == nil || *r.TargetPort != in.targetPort) {
		req.TargetPort, next.TargetPort = api.SetTo(in.targetPort), &in.targetPort
	}
	if in.changed("target-scheme") && in.targetScheme != deref(r.TargetScheme) {
		req.TargetScheme, next.TargetScheme = api.SetTo(in.targetScheme), &in.targetScheme
	}
	if deref(r.Endpoint) != "" {
		req.Endpoint, next.Endpoint = api.SetNull[string](), nil
	}
	return nil
}

func logDestination(r api.LogReceiver) string {
	where := logTarget(r, nil)
	if u, err := url.Parse(deref(r.Endpoint)); err == nil && u.Host != "" {
		port := u.Port()
		if port == "" {
			port = "443"
		}
		where = u.Scheme + "://" + strings.ToLower(u.Hostname()) + ":" + port
	}
	return strings.Join([]string{where, deref(r.CACertificate), deref(r.TLSServerName)}, "\x00")
}

func (d logDeps) logLogin(cmd *cobra.Command, auth, file, why string) (api.LogReceiverLogin, error) {
	login := api.LogReceiverLogin{"type": api.Secret(auth)}
	fields := api.LogReceiverAuthFields[auth]
	if len(fields) == 0 {
		return login, nil
	}
	if file != "" {
		file = strings.TrimSpace(file)
		text, err := readRawInput("--credentials-file", file, cmd.InOrStdin(), d.interactive)
		if err != nil {
			return nil, err
		}
		if info, err := os.Stat(file); file != "-" && err == nil && runtime.GOOS != "windows" && info.Mode().IsRegular() && info.Mode().Perm()&0o044 != 0 {
			fmt.Fprintf(cmd.ErrOrStderr(), "Warning: %s can be read by others on this computer; restrict it with: chmod 600 %s\n", file, file)
		}
		if err := parseLogCredentials(text, fields, login); err != nil {
			return nil, err
		}
		if missing := missingLogFields(login, fields); len(missing) > 0 {
			return nil, exit.New(exit.CodeUsage, "--credentials-file has no "+strings.Join(missing, ", "))
		}
		return login, nil
	}
	for _, field := range fields {
		login[field] = api.Secret(os.Getenv(logCredentialEnv(field)))
	}
	missing := missingLogFields(login, fields)
	if len(missing) == 0 {
		return login, nil
	}
	in, errOut := cmd.InOrStdin(), cmd.ErrOrStderr()
	if !d.interactive(in) {
		vars := make([]string, len(fields))
		for i, field := range fields {
			vars[i] = "$" + logCredentialEnv(field)
		}
		return nil, exit.New(exit.CodeUsage, fmt.Sprintf("%smissing credentials: %s; pass --credentials-file FILE (or - for stdin) with field=value lines, or set %s",
			why, strings.Join(missing, ", "), strings.Join(vars, ", ")))
	}
	if why != "" {
		fmt.Fprintln(errOut, "The receiver's credentials are needed again, because they cannot be read back.")
	}
	for _, field := range missing {
		value, err := askLogCredential(field, in, errOut)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(value) == "" {
			return nil, exit.New(exit.CodeCancelled, "no "+field+" given; nothing was changed")
		}
		login[field] = api.Secret(value)
	}
	return login, nil
}

func logCredentialEnv(field string) string { return logCredentialEnvPrefix + strings.ToUpper(field) }

func missingLogFields(login api.LogReceiverLogin, fields []string) []string {
	var missing []string
	for _, field := range fields {
		if strings.TrimSpace(string(login[field])) == "" {
			missing = append(missing, field)
		}
	}
	return missing
}

func parseLogCredentials(text string, fields []string, login api.LogReceiverLogin) error {
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if trimmed := strings.TrimSpace(line); trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		field, value, ok := strings.Cut(line, "=")
		if field = strings.ToLower(strings.TrimSpace(field)); !ok || !slices.Contains(fields, field) {
			return exit.New(exit.CodeUsage, fmt.Sprintf("--credentials-file line %d is not a field=value line for one of: %s", i+1, strings.Join(fields, ", ")))
		}
		login[field] = api.Secret(value)
	}
	return nil
}

var hiddenLogInput = func(in io.Reader) (read func() ([]byte, error), ok bool) {
	f, ok := in.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return nil, false
	}
	return func() ([]byte, error) { return term.ReadPassword(int(f.Fd())) }, true
}

func askLogCredential(field string, in io.Reader, errOut io.Writer) (string, error) {
	label := map[string]string{
		"username": "User name:", "password": "Password:", "api_key": "API key:", "access_key_id": "Access key ID:",
		"secret_access_key": "Secret access key:", "region": "Region:", "service": "Service (es or aoss):",
	}[field]
	fmt.Fprint(errOut, ui.Question(errOut, label)+" ")
	hidden := field == "password" || field == "api_key" || field == "secret_access_key"
	if read, ok := hiddenLogInput(in); ok && hidden {
		b, err := read()
		fmt.Fprintln(errOut)
		if err != nil {
			return "", exit.Wrap(exit.CodeGeneral, fmt.Errorf("read %s: %w", field, err))
		}
		return string(b), nil
	}
	var line []byte
	b := make([]byte, 1)
	for len(line) < maxInputSize {
		n, err := in.Read(b)
		if n == 1 {
			if b[0] == '\n' {
				break
			}
			line = append(line, b[0])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", exit.Wrap(exit.CodeGeneral, fmt.Errorf("read %s: %w", field, err))
		}
	}
	return strings.TrimSuffix(string(line), "\r"), nil
}
