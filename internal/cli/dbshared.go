// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/ui"
)

// The databases, caches and storage of `lyngbak addons` (an app's add-ons)
// and `lyngbak services` (the workspace's standalone services) share one
// implementation: the commands below act on an api.Addon through dbOps,
// and dbSpec and dbTarget carry the wording and paths that differ.

const secretMask = "••••"

// dbOps are the calls on one add-on or service, addressed by UUID.
type dbOps interface {
	Get(ctx context.Context, id string) (*api.Addon, error)
	Update(ctx context.Context, id string, req api.UpdateAddonRequest) (*api.Addon, error)
	Delete(ctx context.Context, id string) error
	SetState(ctx context.Context, id, state string) (string, error)
	RotatePassword(ctx context.Context, id string) (message, password string, err error)
	Backups(ctx context.Context, id string) (*api.AddonBackups, error)
	Restore(ctx context.Context, id string, req api.RestoreAddonRequest) (string, error)
	Reset(ctx context.Context, id string) (string, error)
	CreateReplica(ctx context.Context, id string, req api.CreateReplicaRequest) (*api.Addon, error)
	Promote(ctx context.Context, id string) (string, error)
	PromoteExternal(ctx context.Context, id string) (string, error)
	Logs(ctx context.Context, id string, limit int, before time.Time) (*api.StoredLogs, error)
}

// addonOps are dbOps on the add-ons of one app.
type addonOps struct {
	client  *api.Client
	appUUID string
}

func (o addonOps) Get(ctx context.Context, id string) (*api.Addon, error) {
	return o.client.GetAddon(ctx, o.appUUID, id)
}

func (o addonOps) Update(ctx context.Context, id string, req api.UpdateAddonRequest) (*api.Addon, error) {
	return o.client.UpdateAddon(ctx, o.appUUID, id, req)
}

func (o addonOps) Delete(ctx context.Context, id string) error {
	return o.client.DeleteAddon(ctx, o.appUUID, id)
}

func (o addonOps) SetState(ctx context.Context, id, state string) (string, error) {
	return o.client.SetAddonState(ctx, o.appUUID, id, state)
}

func (o addonOps) RotatePassword(ctx context.Context, id string) (string, string, error) {
	return o.client.RotateAddonPassword(ctx, o.appUUID, id)
}

func (o addonOps) Backups(ctx context.Context, id string) (*api.AddonBackups, error) {
	return o.client.AddonBackups(ctx, o.appUUID, id)
}

func (o addonOps) Restore(ctx context.Context, id string, req api.RestoreAddonRequest) (string, error) {
	return o.client.RestoreAddonBackup(ctx, o.appUUID, id, req)
}

func (o addonOps) Reset(ctx context.Context, id string) (string, error) {
	return o.client.ResetAddonDatabase(ctx, o.appUUID, id)
}

func (o addonOps) CreateReplica(ctx context.Context, id string, req api.CreateReplicaRequest) (*api.Addon, error) {
	return o.client.CreateAddonReplica(ctx, o.appUUID, id, req)
}

func (o addonOps) Promote(ctx context.Context, id string) (string, error) {
	return o.client.PromoteAddonReplica(ctx, o.appUUID, id)
}

func (o addonOps) PromoteExternal(ctx context.Context, id string) (string, error) {
	return o.client.PromoteAddonExternal(ctx, o.appUUID, id)
}

func (o addonOps) Logs(ctx context.Context, id string, limit int, before time.Time) (*api.StoredLogs, error) {
	return o.client.AddonLogs(ctx, o.appUUID, id, limit, before)
}

// dbSpec is the wording of one command group and how it finds its items.
type dbSpec struct {
	noun    string // "add-on"
	cmd     string // "addons"
	args    string // " [APP]": what follows NAME in Use
	maxArgs int
	help    string // closes every Long
	words   *strings.Replacer

	interactive func(io.Reader) bool
	// resolve finds the item args[0] names.
	resolve func(cmd *cobra.Command, args []string) (*dbTarget, error)
	// show fetches the item's details with its connection details, and the
	// rows the detail view adds after State.
	show        func(t *dbTarget) (api.Addon, []detailRow, error)
	deleteLong  string
	deleteItems func(t *dbTarget) []string // after "deletes all data", before the replicas
	rotateLong  string
	autoSleep   autoSleepHelp
}

// autoSleepHelp says what --auto-sleep means: an add-on sleeps with its
// app, a standalone service when idle on Usage Billing.
type autoSleepHelp struct {
	create, update, on, off string
}

var addonAutoSleepHelp = autoSleepHelp{
	create: "PostgreSQL: sleep whenever the app sleeps (--auto-sleep=false keeps it running)",
	update: "PostgreSQL sleeps with its app",
	on:     "PostgreSQL: sleep whenever the app sleeps",
	off:    "PostgreSQL: keep running while the app sleeps",
}

// newDBSpec builds the spec; the help and messages are written for
// add-ons and reworded for the noun given.
func newDBSpec(noun, nounCap, an, plural, cmd string) *dbSpec {
	return &dbSpec{
		noun: noun, cmd: cmd, autoSleep: addonAutoSleepHelp,
		words: strings.NewReplacer("an add-on", an, "add-ons", plural, "add-on", noun, "Add-on", nounCap, "addons", cmd),
	}
}

// w rewords text written for add-ons.
func (s *dbSpec) w(text string) string { return s.words.Replace(text) }

func (s *dbSpec) use(verb string) string { return verb + " NAME" + s.args }

func (s *dbSpec) argsValidator() cobra.PositionalArgs { return cobra.RangeArgs(1, s.maxArgs) }

// dbTarget is a resolved add-on or service with the client and wording
// the commands need.
type dbTarget struct {
	ctx    context.Context
	client *api.Client
	spec   *dbSpec
	ops    dbOps
	item   api.Addon
	all    []api.Addon  // its siblings, to find read replicas
	app    *api.App     // the add-on's app; nil for a service
	svc    *api.Service // the service's details; nil for an add-on

	project string // the service's project name

	subject  string // whose billing decides sizing: `app "web"`, `service "pg"`
	prep     string // in confirmations: "of" `app "web"`, "in" `project "p"`
	owner    string
	from     string // after "Deleted add-on "x"": ` from app "web"`
	forWhat  string // after "a read replica of "x"": ` for app "web"`
	billing  string // resource, pay_per_use or workspace_pool
	compute  string // where it runs, for "runs on compute X"
	listHint string // "lyngbak addons web"
	argHint  string // " web": the command's trailing argument
}

func (t *dbTarget) getHint(name string) string {
	return "lyngbak " + t.spec.cmd + " get " + name + t.argHint
}

// usageBilling reports a placement with no compute: sized by --size and,
// on pay_per_use, billed per workload.
func usageBilling(billing string) bool {
	return billing == "pay_per_use" || billing == "workspace_pool"
}

func isStorage(typ string) bool { return typ == "storage" || typ == "shared_storage" }

type detailRow struct{ key, value string }

func (s *dbSpec) newGetCmd() *cobra.Command {
	var reveal bool
	cmd := withJSON(&cobra.Command{
		Use:   s.use("get"),
		Short: s.w("Show an add-on and how to connect to it"),
		Long: s.w("Show an add-on's settings and connection details. The password, connection\n"+
			"URLs and psql command are masked unless --reveal is given.\n\n") + s.help,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          s.argsValidator(),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.resolve(cmd, args)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) && t.svc != nil {
				return printJSON(cmd, serviceForJSON(*t.svc, reveal))
			}
			a, extra, err := s.show(t)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, addonForJSON(a, reveal))
			}
			printDB(cmd.OutOrStdout(), a, reveal, extra)
			return nil
		},
	})
	cmd.Flags().BoolVar(&reveal, "reveal", false, "Show the password and connection URLs")
	return cmd
}

// printDB prints an add-on or service; extra rows follow State.
func printDB(w io.Writer, a api.Addon, reveal bool, extra []detailRow) {
	row := func(k, v string) { fmt.Fprintf(w, "%-12s %s\n", k+":", v) }
	row("Name", a.Name)
	row("Label", dash(a.Label))
	typ := a.Type
	if v := a.Version(); v != "" {
		typ += " " + v
	}
	row("Type", typ)
	row("UUID", a.UUID)
	row("State", dash(a.State))
	for _, r := range extra {
		row(r.key, r.value)
	}
	if !isStorage(a.Type) {
		row("CPU", addonCPU(a))
		row("RAM", addonRAM(a))
	}
	row("Disk", addonDisk(a))
	if a.Type == "postgres" {
		role := dash(deref(a.Role))
		if p := deref(a.PrimaryAddonUUID); p != "" {
			role += " of " + p
		}
		if a.IsExternalReplica() {
			role = "external replica"
		}
		row("Role", role)
		row("Instances", strconv.Itoa(a.Instances()))
		row("Public", onOff(a.PublicAccess()))
		if a.BackupEnabled != nil {
			b := "off"
			if *a.BackupEnabled {
				b = "on, schedule " + dash(deref(a.ScheduledBackup))
			}
			row("Backups", b)
		}
		if a.AutoSleep != nil {
			row("Auto-sleep", onOff(*a.AutoSleep))
		}
		if len(a.Replicas) > 0 {
			names := make([]string, 0, len(a.Replicas))
			for _, r := range a.Replicas {
				names = append(names, r.Name+" ("+dash(r.State)+")")
			}
			row("Replicas", strings.Join(names, ", "))
		}
	}
	if a.Var != nil && a.Var.Key != "" {
		row("App var", a.Var.Key)
	}
	cd := a.ConnectionDetails
	if cd == nil || cd.Internal == nil {
		return
	}
	in := cd.Internal
	secret := func(s string) string {
		if reveal {
			return s
		}
		return maskSecret(s, in.Password)
	}
	fmt.Fprintln(w, "Connection (inside Lyngbak):")
	crow := func(k, v string) { fmt.Fprintf(w, "  %-10s %s\n", k+":", v) }
	crow("Host", dash(in.Hostname))
	crow("Port", dash(string(in.Port)))
	if in.Username != "" {
		crow("User", in.Username)
	}
	if in.Database != "" {
		crow("Database", string(in.Database))
	}
	if in.Password != "" {
		pw := secretMask
		if reveal {
			pw = in.Password
		}
		crow("Password", pw)
	}
	if in.ConnectionURL != "" {
		crow("URL", secret(in.ConnectionURL))
	}
	if ex := cd.External; ex != nil && (ex.ExternalConnectionURL != "" || ex.PSQLCommand != "") {
		fmt.Fprintln(w, "Connection (public):")
		if ex.ExternalConnectionURL != "" {
			crow("URL", secret(ex.ExternalConnectionURL))
		}
		if ex.PSQLCommand != "" {
			crow("psql", secret(ex.PSQLCommand))
		}
	}
	if !reveal && in.Password != "" {
		fmt.Fprintln(w, "Show the password and URLs with --reveal.")
	}
}

// addonForJSON is a with the secrets printDB masks masked the same way,
// unless reveal.
func addonForJSON(a api.Addon, reveal bool) api.Addon {
	if reveal {
		return a
	}
	password := ""
	if a.ConnectionDetails != nil && a.ConnectionDetails.Internal != nil {
		password = a.ConnectionDetails.Internal.Password
	}
	a.ConnectionDetails = maskConnection(a.ConnectionDetails)
	if a.Var != nil {
		v := *a.Var
		v.Value = maskSecret(v.Value, password)
		a.Var = &v
	}
	a.Settings = maskSettings(a.Settings)
	return a
}

func serviceForJSON(s api.Service, reveal bool) api.Service {
	if reveal {
		return s
	}
	s.ConnectionDetails = maskConnection(s.ConnectionDetails)
	if s.Addons != nil {
		addons := make([]api.ServiceAddon, len(s.Addons))
		for i, a := range s.Addons {
			a.Settings = maskSettings(a.Settings)
			addons[i] = a
		}
		s.Addons = addons
	}
	return s
}

// maskConnection returns a copy of cd with the password and the URLs and
// psql command that carry it masked.
func maskConnection(cd *api.ConnectionDetails) *api.ConnectionDetails {
	if cd == nil {
		return nil
	}
	masked := api.ConnectionDetails{}
	password := ""
	if in := cd.Internal; in != nil {
		password = in.Password
		c := *in
		c.Password = hideValue(in.Password, false)
		c.ConnectionURL = maskSecret(in.ConnectionURL, password)
		masked.Internal = &c
	}
	if ex := cd.External; ex != nil {
		c := *ex
		c.ExternalConnectionURL = maskSecret(ex.ExternalConnectionURL, password)
		c.PSQLCommand = maskSecret(ex.PSQLCommand, password)
		masked.External = &c
	}
	return &masked
}

var secretSettingPattern = regexp.MustCompile("(?i)password|secret|token|key")

// maskSettings masks the settings whose name says they hold a credential,
// such as an external replica's replication password or TLS key.
func maskSettings(settings map[string]any) map[string]any {
	if settings == nil {
		return nil
	}
	out := make(map[string]any, len(settings))
	for k, v := range settings {
		if str, ok := v.(string); ok && secretSettingPattern.MatchString(k) {
			v = hideValue(str, false)
		}
		out[k] = v
	}
	return out
}

// maskSecret hides the password wherever it appears in s, and the password
// part of a URL even when it differs from the current password (a stale
// URL after a rotation).
func maskSecret(s, password string) string {
	s = urlPattern.ReplaceAllStringFunc(s, maskURLPassword)
	if password == "" {
		return s
	}
	s = strings.ReplaceAll(s, password, secretMask)
	// Escaped forms differ from the raw one only in their %XX sequences,
	// whose hex digits may be either case; matching case-insensitively can
	// only hide more.
	for _, form := range []string{url.QueryEscape(password), url.PathEscape(password), strings.TrimPrefix(url.UserPassword("", password).String(), ":")} {
		if form != password {
			s = regexp.MustCompile("(?i)"+regexp.QuoteMeta(form)).ReplaceAllLiteralString(s, secretMask)
		}
	}
	return s
}

// urlPattern finds URLs in free text such as a psql command line.
var urlPattern = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s"'<>]+`)

// maskPlaceholder stands in for the password while the URL is rebuilt,
// since url.URL.String would percent-encode the mask itself.
const maskPlaceholder = "LYNGBAKMASKEDPASSWORD"

// maskURLPassword rebuilds a URL with its password replaced, whatever its
// encoding. A URL without a password, or one that does not parse, is kept.
func maskURLPassword(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	if _, ok := u.User.Password(); !ok {
		return raw
	}
	u.User = url.UserPassword(u.User.Username(), maskPlaceholder)
	return strings.Replace(u.String(), ":"+maskPlaceholder+"@", ":"+secretMask+"@", 1)
}

// addonCreateFlags are the flags of `addons create` and `services create`.
type addonCreateFlags struct {
	label      string
	size       string
	cpu, ram   float64
	disk       float64
	instances  int
	public     bool
	autoSleep  bool
	version    string
	mountPoint string
	access     string
	subPath    string
	yes        bool
	// External replica (PostgreSQL replicating a database outside Lyngbak).
	externalHost string
	externalPort int
	auth         string
	replUser     string
	caCrt        string
	tlsCrt       string
	tlsKey       string
}

// addFlags adds the sizing, settings and external replica flags of
// a create command; --sub-path only when withSubPath.
func (f *addonCreateFlags) addFlags(cmd *cobra.Command, withSubPath bool, sleep autoSleepHelp) {
	fl := cmd.Flags()
	fl.StringVar(&f.label, "label", "", "Display name (default: the type)")
	fl.StringVar(&f.size, "size", "", "Usage Billing size, e.g. hobby-1c-1g (see: lyngbak sizes)")
	fl.Float64Var(&f.cpu, "cpu", 0, "CPU cores, on a compute")
	fl.Float64Var(&f.ram, "ram", 0, "RAM in MiB, on a compute")
	fl.Float64Var(&f.disk, "disk", 0, "Disk in GiB")
	fl.IntVar(&f.instances, "instances", 0, "PostgreSQL instances: 1, or 3, 5, 7 for an HA cluster")
	fl.BoolVar(&f.public, "public", false, "PostgreSQL: reachable from the internet")
	fl.BoolVar(&f.autoSleep, "auto-sleep", false, sleep.create)
	fl.StringVar(&f.version, "version", "", "Database version (postgres 13–18, mysql 8.0|8.2, valkey 7)")
	fl.StringVar(&f.mountPoint, "mount-point", "", "Storage: path in the container, e.g. /data")
	fl.StringVar(&f.access, "access", "", "Storage: RWO (one node) or RWX (shared)")
	if withSubPath {
		fl.StringVar(&f.subPath, "sub-path", "", "Storage: subdirectory of the volume to mount (RWX only)")
	}
	fl.BoolVarP(&f.yes, "yes", "y", false, "Create without the price confirmation")
	fl.StringVar(&f.externalHost, "external-host", "", "External replica: host of the source PostgreSQL")
	fl.IntVar(&f.externalPort, "external-port", 0, "External replica: port of the source PostgreSQL")
	fl.StringVar(&f.auth, "auth", "", "External replica: password or tls")
	fl.StringVar(&f.replUser, "replication-user", "", "External replica: user for the replication connection")
	fl.StringVar(&f.caCrt, "ca-crt", "", "External replica, --auth tls: CA certificate file")
	fl.StringVar(&f.tlsCrt, "tls-crt", "", "External replica, --auth tls: client certificate file")
	fl.StringVar(&f.tlsKey, "tls-key", "", "External replica, --auth tls: client key file")
}

var externalReplicaFlags = []string{"external-host", "external-port", "auth", "replication-user", "ca-crt", "tls-crt", "tls-key"}

// buildExternalReplica validates the external replica flags and fills the
// request, reading the replication password from stdin or the TLS files.
// Nothing here is sent before every check passes. cmdName names the
// command in the empty-password hint.
func buildExternalReplica(cmd *cobra.Command, interactive func(io.Reader) bool, cmdName, typ string, f addonCreateFlags, req *api.CreateAddonRequest) error {
	changed := cmd.Flags().Changed
	external := false
	for _, flag := range externalReplicaFlags {
		external = external || changed(flag)
	}
	if !external {
		return nil
	}
	if typ != "postgres" {
		return exit.New(exit.CodeUsage, "external replicas are PostgreSQL only")
	}
	host := strings.TrimSpace(f.externalHost)
	if host == "" {
		return exit.New(exit.CodeUsage, "an external replica needs --external-host")
	}
	if f.externalPort < 1 || f.externalPort > 65535 {
		return exit.New(exit.CodeUsage, "an external replica needs --external-port from 1 to 65535")
	}
	auth := strings.ToLower(strings.TrimSpace(f.auth))
	if auth != "password" && auth != "tls" {
		return exit.New(exit.CodeUsage, "an external replica needs --auth password or --auth tls")
	}
	user := strings.TrimSpace(f.replUser)
	if user == "" {
		return exit.New(exit.CodeUsage, "an external replica needs --replication-user")
	}
	if changed("instances") && f.instances != 1 {
		return exit.New(exit.CodeUsage, "an external replica runs one instance; drop --instances")
	}
	port := f.externalPort
	req.CreationMode = "external_replica"
	req.ExternalHost, req.ExternalPort, req.AuthType, req.ReplicationUsername = host, &port, auth, user
	if auth == "password" {
		for _, flag := range []string{"ca-crt", "tls-crt", "tls-key"} {
			if changed(flag) {
				return exit.New(exit.CodeUsage, fmt.Sprintf("--%s is for --auth tls", flag))
			}
		}
		in := cmd.InOrStdin()
		pw, err := readVarValue("the replication password", in, bufio.NewReader(in), interactive(in), cmd.ErrOrStderr())
		if err != nil {
			return err
		}
		if strings.TrimSpace(pw) == "" {
			return exit.New(exit.CodeUsage, "the replication password is empty; pipe it on stdin, e.g. lyngbak "+cmdName+" create postgres … --auth password < password.txt")
		}
		req.ReplicationPassword = pw
		return nil
	}
	files := []struct {
		flag, path string
		dst        *string
	}{{"ca-crt", f.caCrt, &req.CACrt}, {"tls-crt", f.tlsCrt, &req.TLSCrt}, {"tls-key", f.tlsKey, &req.TLSKey}}
	for _, file := range files {
		if strings.TrimSpace(file.path) == "" {
			return exit.New(exit.CodeUsage, "--auth tls needs --ca-crt, --tls-crt and --tls-key")
		}
	}
	for _, file := range files {
		b, err := os.ReadFile(file.path)
		if err != nil {
			return exit.Wrap(exit.CodeUsage, fmt.Errorf("read --%s: %w", file.flag, err))
		}
		*file.dst = string(b)
	}
	return nil
}

func checkInstances(n int) error {
	if !slices.Contains(api.AddonInstances, n) {
		return exit.New(exit.CodeUsage, fmt.Sprintf("--instances must be 1, 3, 5 or 7, not %d", n))
	}
	return nil
}

// buildCreateRequest validates the flags that need no request and builds
// the body; sizing is settled once the billing is known. plural names the
// kind in the PostgreSQL-only refusal ("add-ons", "services").
func buildCreateRequest(cmd *cobra.Command, plural, typ string, f addonCreateFlags) (api.CreateAddonRequest, error) {
	changed := cmd.Flags().Changed
	req := api.CreateAddonRequest{Type: typ, Label: strings.TrimSpace(f.label)}
	if req.Label == "" {
		req.Label = typ
	}
	if typ != "postgres" {
		for _, flag := range []string{"instances", "public", "auto-sleep"} {
			if changed(flag) {
				return req, exit.New(exit.CodeUsage, fmt.Sprintf("--%s is only for PostgreSQL %s, not %s", flag, plural, typ))
			}
		}
	}
	if changed("size") && (changed("cpu") || changed("ram")) {
		return req, exit.New(exit.CodeUsage, "--size and --cpu/--ram are alternatives; --size on Usage Billing, --cpu/--ram on a compute")
	}
	for _, n := range []struct {
		name string
		v    float64
	}{{"cpu", f.cpu}, {"ram", f.ram}, {"disk", f.disk}} {
		if changed(n.name) && n.v <= 0 {
			return req, exit.New(exit.CodeUsage, fmt.Sprintf("--%s must be greater than 0", n.name))
		}
	}
	if typ == "storage" {
		for _, flag := range []string{"size", "cpu", "ram", "version"} {
			if changed(flag) {
				return req, exit.New(exit.CodeUsage, fmt.Sprintf("--%s does not apply to storage; size it with --disk", flag))
			}
		}
		if strings.TrimSpace(f.mountPoint) == "" {
			return req, exit.New(exit.CodeUsage, "storage needs --mount-point PATH, e.g. /data")
		}
		access := strings.ToUpper(strings.TrimSpace(f.access))
		if access != "RWO" && access != "RWX" {
			return req, exit.New(exit.CodeUsage, "storage needs --access RWO (one node) or RWX (shared)")
		}
		if f.subPath != "" && access != "RWX" {
			return req, exit.New(exit.CodeUsage, "--sub-path needs --access RWX")
		}
		req.MountPoint, req.StorageAccess, req.SubPath = strings.TrimSpace(f.mountPoint), access, f.subPath
	} else {
		for _, flag := range []string{"mount-point", "access", "sub-path"} {
			if changed(flag) {
				return req, exit.New(exit.CodeUsage, fmt.Sprintf("--%s is only for storage", flag))
			}
		}
		v := strings.TrimSpace(f.version)
		if v == "" {
			v = addonVersions[typ]
		}
		switch typ {
		case "postgres":
			req.PostgresVersion = v
		case "mysql":
			req.MySQLVersion = v
		case "valkey":
			req.ValkeyVersion = v
		}
	}
	if changed("instances") {
		if err := checkInstances(f.instances); err != nil {
			return req, err
		}
		req.Instances = &f.instances
	}
	if changed("public") {
		req.PublicAccess = &f.public
	}
	if changed("auto-sleep") {
		req.AutoSleep = &f.autoSleep
	}
	if changed("disk") {
		req.DiskSize = &f.disk
	}
	if changed("cpu") {
		req.CPUSize = &f.cpu
	}
	if changed("ram") {
		req.RAMSize = &f.ram
	}
	req.Size = strings.TrimSpace(f.size)
	return req, nil
}

// sizeWorkload is the workload GET /workspace/pay_per_use/sizes takes for
// an add-on type; it only changes which free size is listed.
func sizeWorkload(typ string) string {
	switch typ {
	case "postgres", "valkey":
		return typ
	}
	return "app"
}

// confirmUsageCreate settles the sizing of a new item on Usage Billing
// (t.billing) and, on pay_per_use, shows the price and asks.
func (t *dbTarget) confirmUsageCreate(cmd *cobra.Command, req api.CreateAddonRequest, yes bool) error {
	errOut := cmd.ErrOrStderr()
	s := t.spec
	if req.CPUSize != nil || req.RAMSize != nil {
		return exit.New(exit.CodeUsage, fmt.Sprintf("%s is on Usage Billing; size the %s with --size (see: lyngbak sizes), not --cpu/--ram", t.subject, s.noun))
	}
	payPerUse := t.billing == "pay_per_use"
	if isStorage(req.Type) {
		if !payPerUse {
			return nil
		}
		disk := formatGiB(0.1)
		if req.DiskSize != nil {
			disk = formatGiB(*req.DiskSize)
		}
		summary := fmt.Sprintf("About to create storage of %s%s on Usage Billing; disk is billed per GiB while it exists.\n%s",
			disk, t.forWhat, minimumNote)
		return confirmSpend(summary, s.w("Create this add-on?"), yes, s.interactive, cmd.InOrStdin(), errOut)
	}
	sizes, err := t.client.ListUsageSizes(t.ctx, "", sizeWorkload(req.Type))
	if err != nil {
		return err
	}
	if req.Size == "" {
		return exit.New(exit.CodeUsage, fmt.Sprintf("%s is on Usage Billing; pass --size, one of: %s (see: lyngbak sizes)", t.subject, strings.Join(paidSizeIDs(sizes), ", ")))
	}
	size, ok := findPaidSize(sizes, req.Size)
	if !ok {
		return exit.New(exit.CodeUsage, fmt.Sprintf("unknown size %q; available sizes: %s; see: lyngbak sizes", req.Size, strings.Join(paidSizeIDs(sizes), ", ")))
	}
	instances := 1
	if req.Instances != nil {
		instances = *req.Instances
	}
	if !payPerUse {
		return nil
	}
	summary := fmt.Sprintf("About to create a %s %s%s on Usage Billing at %s (%s CPU, %s)%s, %s.\n%s",
		req.Type, s.noun, t.forWhat, size.ID, formatCPU(size.CPU), formatMiB(float64(size.RAMMB)), instancesNote(instances),
		monthlyPrice(size, instances), minimumNote)
	return confirmSpend(summary, s.w("Create this add-on?"), yes, s.interactive, cmd.InOrStdin(), errOut)
}

// monthlyPrice is what n instances of size cost running all month, or
// priceNotAvailable.
func monthlyPrice(size api.UsageSize, n int) string {
	if size.MonthlyInCents == nil {
		return priceNotAvailable
	}
	return fmt.Sprintf("for up to %s/month while running, plus disk", formatCents(*size.MonthlyInCents*n))
}

const minimumNote = "The first Usage Billing workload starts a $5/month workspace minimum unless the workspace already pays for something."

func instancesNote(n int) string {
	if n <= 1 {
		return ""
	}
	return fmt.Sprintf(" × %d instances", n)
}

// addonUpdateFlags are the flags of `update`.
type addonUpdateFlags struct {
	label          string
	size           string
	cpu, ram, disk float64
	instances      int
	schedule       string
	yes            bool
}

func (s *dbSpec) newUpdateCmd() *cobra.Command {
	var f addonUpdateFlags
	cmd := &cobra.Command{
		Use:   s.use("update"),
		Short: s.w("Change an add-on's label, size or settings"),
		Long: s.w("Change an add-on without losing data. Only the flags given change; the output\n"+
			"lists what changed.\n\n"+
			"  --label L                          display name\n"+
			"  --size S | --cpu C --ram R         Usage Billing size, or compute CPU/RAM\n"+
			"  --disk D                           disk in GiB (it only grows)\n"+
			"  --instances 1|3|5|7                PostgreSQL instances\n"+
			"  --public / --no-public             PostgreSQL public access\n"+
			"  --backups / --no-backups           PostgreSQL automatic backups\n"+
			"  --backup-schedule CRON             6-field cron, e.g. \"0 0 3 * * *\"\n"+
			"  --auto-sleep / --no-auto-sleep     "+s.autoSleep.update+"\n\n"+
			"On Usage Billing a change that raises the price shows it and asks; --yes\n"+
			"skips the prompt (required without a terminal).\n\n") + s.help,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          s.argsValidator(),
		RunE: func(cmd *cobra.Command, args []string) error {
			return s.update(cmd, args, f)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.label, "label", "", "Display name")
	fl.StringVar(&f.size, "size", "", "Usage Billing size (see: lyngbak sizes)")
	fl.Float64Var(&f.cpu, "cpu", 0, "CPU cores, on a compute")
	fl.Float64Var(&f.ram, "ram", 0, "RAM in MiB, on a compute")
	fl.Float64Var(&f.disk, "disk", 0, "Disk in GiB (only grows)")
	fl.IntVar(&f.instances, "instances", 0, "PostgreSQL instances: 1, 3, 5 or 7")
	fl.Bool("public", false, "PostgreSQL: make it reachable from the internet")
	fl.Bool("no-public", false, "PostgreSQL: make it private")
	fl.Bool("backups", false, "PostgreSQL: turn automatic backups on")
	fl.Bool("no-backups", false, "PostgreSQL: turn automatic backups off")
	fl.StringVar(&f.schedule, "backup-schedule", "", "PostgreSQL: backup schedule, 6-field cron")
	fl.Bool("auto-sleep", false, s.autoSleep.on)
	fl.Bool("no-auto-sleep", false, s.autoSleep.off)
	fl.BoolVarP(&f.yes, "yes", "y", false, "Apply a price increase without asking")
	return cmd
}

// onOffFlag reads a --x/--no-x pair: nil when neither is given.
func onOffFlag(cmd *cobra.Command, name string) (*bool, error) {
	on, off := cmd.Flags().Changed(name), cmd.Flags().Changed("no-"+name)
	if on && off {
		return nil, exit.New(exit.CodeUsage, fmt.Sprintf("--%s and --no-%s contradict each other", name, name))
	}
	if !on && !off {
		return nil, nil
	}
	flag := name
	if off {
		flag = "no-" + name
	}
	v, _ := cmd.Flags().GetBool(flag)
	if off {
		v = !v
	}
	return &v, nil
}

func (s *dbSpec) update(cmd *cobra.Command, args []string, f addonUpdateFlags) error {
	changed := cmd.Flags().Changed
	var req api.UpdateAddonRequest
	var err error
	if req.PublicAccess, err = onOffFlag(cmd, "public"); err != nil {
		return err
	}
	if req.BackupEnabled, err = onOffFlag(cmd, "backups"); err != nil {
		return err
	}
	if req.AutoSleep, err = onOffFlag(cmd, "auto-sleep"); err != nil {
		return err
	}
	if changed("label") {
		l := strings.TrimSpace(f.label)
		if l == "" {
			return exit.New(exit.CodeUsage, "--label is empty")
		}
		req.Label = &l
	}
	if changed("size") && (changed("cpu") || changed("ram")) {
		return exit.New(exit.CodeUsage, "--size and --cpu/--ram are alternatives; --size on Usage Billing, --cpu/--ram on a compute")
	}
	req.Size = strings.TrimSpace(f.size)
	for _, n := range []struct {
		name string
		v    float64
		dst  **float64
	}{{"cpu", f.cpu, &req.CPUSize}, {"ram", f.ram, &req.RAMSize}, {"disk", f.disk, &req.DiskSize}} {
		if !changed(n.name) {
			continue
		}
		if n.v <= 0 {
			return exit.New(exit.CodeUsage, fmt.Sprintf("--%s must be greater than 0", n.name))
		}
		v := n.v
		*n.dst = &v
	}
	if changed("instances") {
		if err := checkInstances(f.instances); err != nil {
			return err
		}
		req.Instances = &f.instances
	}
	if changed("backup-schedule") {
		sched := strings.TrimSpace(f.schedule)
		if len(strings.Fields(sched)) != 6 {
			return exit.New(exit.CodeUsage, "--backup-schedule takes a 6-field cron expression (second minute hour day month weekday), e.g. \"0 0 3 * * *\"")
		}
		req.ScheduledBackup = &sched
	}
	if req == (api.UpdateAddonRequest{}) {
		return exit.New(exit.CodeUsage, "nothing to change; pass at least one of --label, --size, --cpu, --ram, --disk, --instances, --public, --backups, --backup-schedule, --auto-sleep (or their --no- forms)")
	}

	t, err := s.resolve(cmd, args)
	if err != nil {
		return err
	}
	a := t.item
	if isStorage(a.Type) && (req.Size != "" || req.CPUSize != nil || req.RAMSize != nil) {
		return exit.New(exit.CodeUsage, "storage has no CPU or RAM; resize it with --disk")
	}
	if a.Type != "postgres" {
		for _, flag := range []string{"instances", "public", "no-public", "backups", "no-backups", "backup-schedule", "auto-sleep", "no-auto-sleep"} {
			if changed(flag) {
				return exit.New(exit.CodeUsage, fmt.Sprintf(s.w("--%s is only for PostgreSQL add-ons; %q is %s"), flag, a.Name, a.Type))
			}
		}
	}
	if req.DiskSize != nil && a.DiskSize != nil && *req.DiskSize < *a.DiskSize {
		return exit.New(exit.CodeUsage, fmt.Sprintf("disk only grows; %q has %s", a.Name, formatGiB(*a.DiskSize)))
	}
	if err := t.confirmUpdate(cmd, req, f.yes); err != nil {
		return err
	}
	updated, err := t.ops.Update(t.ctx, a.UUID, req)
	if err != nil {
		return maybeDone(err, "updated", t.getHint(a.Name))
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Updated %s %q %s %s:\n", s.noun, a.Name, t.prep, t.owner)
	for _, c := range describeUpdate(a, *updated, req) {
		fmt.Fprintf(out, "  %s\n", c)
	}
	return nil
}

// describeUpdate lists each requested change as "what: old → new".
func describeUpdate(before, after api.Addon, req api.UpdateAddonRequest) []string {
	var out []string
	if req.Label != nil {
		out = append(out, fmt.Sprintf("label: %s → %s", dash(before.Label), *req.Label))
	}
	if req.Size != "" {
		out = append(out, fmt.Sprintf("size: %s CPU, %s → %s (%s CPU, %s)", addonCPU(before), addonRAM(before), req.Size, addonCPU(after), addonRAM(after)))
	}
	if req.CPUSize != nil {
		out = append(out, fmt.Sprintf("cpu: %s → %s", addonCPU(before), formatCPU(*req.CPUSize)))
	}
	if req.RAMSize != nil {
		out = append(out, fmt.Sprintf("ram: %s → %s", addonRAM(before), formatMiB(*req.RAMSize)))
	}
	if req.DiskSize != nil {
		out = append(out, fmt.Sprintf("disk: %s → %s", addonDisk(before), formatGiB(*req.DiskSize)))
	}
	if req.Instances != nil {
		out = append(out, fmt.Sprintf("instances: %d → %d", before.Instances(), *req.Instances))
	}
	if req.PublicAccess != nil {
		out = append(out, fmt.Sprintf("public: %s → %s", onOff(before.PublicAccess()), onOff(*req.PublicAccess)))
	}
	if req.BackupEnabled != nil {
		was := "-"
		if before.BackupEnabled != nil {
			was = onOff(*before.BackupEnabled)
		}
		out = append(out, fmt.Sprintf("backups: %s → %s (the cluster applies it shortly)", was, onOff(*req.BackupEnabled)))
	}
	if req.ScheduledBackup != nil {
		out = append(out, fmt.Sprintf("backup schedule: %s → %s", dash(deref(before.ScheduledBackup)), *req.ScheduledBackup))
	}
	if req.AutoSleep != nil {
		was := "-"
		if before.AutoSleep != nil {
			was = onOff(*before.AutoSleep)
		}
		out = append(out, fmt.Sprintf("auto-sleep: %s → %s", was, onOff(*req.AutoSleep)))
	}
	return out
}

// confirmUpdate asks before a change that raises the price on Usage
// Billing: a bigger size, more instances or more disk.
func (t *dbTarget) confirmUpdate(cmd *cobra.Command, req api.UpdateAddonRequest, yes bool) error {
	a := t.item
	if !usageBilling(t.billing) {
		if req.Size != "" {
			return exit.New(exit.CodeUsage, fmt.Sprintf("%s runs on compute %s; resize with --cpu and --ram, not --size", t.subject, t.compute))
		}
		return nil
	}
	if req.CPUSize != nil || req.RAMSize != nil {
		return exit.New(exit.CodeUsage, fmt.Sprintf("%s is on Usage Billing; resize with --size (see: lyngbak sizes), not --cpu/--ram", t.subject))
	}
	if t.billing != "pay_per_use" {
		return nil
	}
	var lines []string
	if req.Size != "" || req.Instances != nil {
		sizes, err := t.client.ListUsageSizes(t.ctx, "", sizeWorkload(a.Type))
		if err != nil {
			return err
		}
		newSize, oldSize, ok := api.UsageSize{}, api.UsageSize{}, false
		if req.Size != "" {
			if newSize, ok = findPaidSize(sizes, req.Size); !ok {
				return exit.New(exit.CodeUsage, fmt.Sprintf("unknown size %q; available sizes: %s; see: lyngbak sizes", req.Size, strings.Join(paidSizeIDs(sizes), ", ")))
			}
		}
		oldSize, oldKnown := sizeOf(sizes, a, newSize.Tier)
		if req.Size == "" {
			newSize, ok = oldSize, oldKnown
		}
		oldN, newN := a.Instances(), a.Instances()
		if req.Instances != nil {
			newN = *req.Instances
		}
		newKnown := ok && newSize.MonthlyInCents != nil
		oldPriced := oldKnown && oldSize.MonthlyInCents != nil
		switch {
		case newKnown && oldPriced:
			if newCost, oldCost := *newSize.MonthlyInCents*newN, *oldSize.MonthlyInCents*oldN; newCost > oldCost {
				lines = append(lines, fmt.Sprintf("Price: up to %s/month (%s%s) → up to %s/month (%s%s) while running, plus disk.",
					formatCents(oldCost), oldSize.ID, instancesNote(oldN), formatCents(newCost), newSize.ID, instancesNote(newN)))
			}
		// Without both prices a different size or more instances may cost
		// more, so it is confirmed either way.
		case newN > oldN || (req.Size != "" && (!oldKnown || !strings.EqualFold(oldSize.ID, newSize.ID))):
			what := newSize.ID
			if !ok {
				what = "the current size"
			}
			price := priceNotAvailable
			if newKnown {
				price = fmt.Sprintf("up to %s/month while running, plus disk", formatCents(*newSize.MonthlyInCents*newN))
			}
			lines = append(lines, fmt.Sprintf("New price (%s%s): %s.", what, instancesNote(newN), price))
		}
	}
	if req.DiskSize != nil && (a.DiskSize == nil || *req.DiskSize > *a.DiskSize) {
		lines = append(lines, fmt.Sprintf("Disk: %s → %s, billed per GiB while it exists.", addonDisk(a), formatGiB(*req.DiskSize)))
	}
	if len(lines) == 0 {
		return nil
	}
	summary := fmt.Sprintf("About to resize %s %q %s %s on Usage Billing.\n%s", t.spec.noun, a.Name, t.prep, t.owner, strings.Join(lines, "\n"))
	return confirmSpend(summary, "Apply this change?", yes, t.spec.interactive, cmd.InOrStdin(), cmd.ErrOrStderr())
}

// sizeOf finds the catalogue size matching the add-on's CPU and RAM. A
// hobby and a pro size can share them; tier picks between the two.
func sizeOf(sizes []api.UsageSize, a api.Addon, tier string) (api.UsageSize, bool) {
	if a.CPUSize == nil || a.RAMSize == nil {
		return api.UsageSize{}, false
	}
	var match []api.UsageSize
	for _, s := range sizes {
		if !s.Free && s.CPU == *a.CPUSize && float64(s.RAMMB) == *a.RAMSize {
			match = append(match, s)
		}
	}
	for _, s := range match {
		if s.Tier == tier {
			return s, true
		}
	}
	if len(match) == 1 {
		return match[0], true
	}
	return api.UsageSize{}, false
}

func (s *dbSpec) newDeleteCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:           s.use("delete"),
		Aliases:       []string{"rm", "remove"},
		Short:         s.w("Permanently delete an add-on and all its data"),
		Long:          s.deleteLong + s.help,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          s.argsValidator(),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.resolve(cmd, args)
			if err != nil {
				return err
			}
			a := t.item
			items := append([]string{"deletes all data in it; this cannot be undone"}, s.deleteItems(t)...)
			// Lyngbak deletes a primary's read replicas with it.
			if names := replicaNames(a, t.all); len(names) > 0 {
				what := "its read replica is"
				if len(names) > 1 {
					what = fmt.Sprintf("its %d read replicas are", len(names))
				}
				items = append(items, fmt.Sprintf("%s deleted with it: %s", what, strings.Join(names, ", ")))
			}
			if t.svc != nil {
				printServiceDeleteSummary(cmd.ErrOrStderr(), t, items)
				if err := confirmTypedName(cmd.InOrStdin(), cmd.ErrOrStderr(), s.interactive, yes, s.noun, a.Name); err != nil {
					return err
				}
			} else if err := t.confirmTyped(cmd, yes, destructive{
				verb: "permanently delete", what: fmt.Sprintf("%s %s %q", a.Type, s.noun, a.Name), prep: t.prep, target: t.owner, items: items,
			}); err != nil {
				return err
			}
			if err := t.ops.Delete(t.ctx, a.UUID); err != nil {
				return maybeDone(err, "deleted", t.listHint)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted %s %q%s.\n", s.noun, a.Name, t.from)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Delete without the confirmation prompt")
	return cmd
}

// printServiceDeleteSummary describes a service about to be deleted in
// the layout of apps delete.
func printServiceDeleteSummary(w io.Writer, t *dbTarget, items []string) {
	fmt.Fprintf(w, "About to permanently delete %s service %q.\n", t.item.Type, t.item.Name)
	fmt.Fprintf(w, "  Workspace: %s\n", boundWorkspaceLabel(t.client))
	if t.compute != "" && t.compute != "-" {
		fmt.Fprintf(w, "  Placement: %s\n", t.compute)
	}
	fmt.Fprintf(w, "  Project:   %s\n", t.project)
	for _, item := range items {
		fmt.Fprintf(w, "%s.\n", strings.ToUpper(item[:1])+item[1:])
	}
}

// confirmTyped guards actions that destroy data: it prints the action like
// confirmDestructive, then --yes proceeds, no terminal refuses (exit 2),
// and otherwise the user must type the item's name (anything else exits 7).
func (t *dbTarget) confirmTyped(cmd *cobra.Command, yes bool, a destructive) error {
	printDestructive(cmd, t.client, a)
	return confirmTypedName(cmd.InOrStdin(), cmd.ErrOrStderr(), t.spec.interactive, yes, t.spec.noun, t.item.Name)
}

func (s *dbSpec) newStateCmd(action string) *cobra.Command {
	var yes bool
	state := map[string]string{"start": api.AddonStart, "stop": api.AddonStop, "restart": api.AddonRestart}[action]
	long := map[string]string{
		"start":   "Start a stopped add-on.",
		"stop":    "Stop an add-on. Apps using it lose their connection until it is started\nagain. Asks for confirmation; --yes skips the prompt (required without a\nterminal).",
		"restart": "Restart an add-on; apps using it lose their connection briefly.",
	}[action]
	cmd := &cobra.Command{
		Use:           s.use(action),
		Short:         strings.ToUpper(action[:1]) + action[1:] + s.w(" an add-on"),
		Long:          s.w(long+" The change is scheduled and takes a moment.\n\n") + s.help,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          s.argsValidator(),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.resolve(cmd, args)
			if err != nil {
				return err
			}
			a := t.item
			if action == "stop" {
				if err := confirmDestructive(cmd, t.client, s.interactive, yes, destructive{
					verb: "stop", what: fmt.Sprintf("%s %q", s.noun, a.Name), prep: t.prep, target: t.owner,
					items: []string{"apps using it lose their connection until it is started again"},
				}); err != nil {
					return err
				}
			}
			msg, err := t.ops.SetState(t.ctx, a.UUID, state)
			if err != nil {
				return maybeDone(err, map[string]string{"start": "started", "stop": "stopped", "restart": "restarted"}[action], t.listHint)
			}
			if msg == "" {
				msg = "Scheduled."
			}
			fmt.Fprintf(cmd.OutOrStdout(), s.w("Add-on %q: %s\nCheck its state with: %s\n"), a.Name, msg, t.listHint)
			return nil
		},
	}
	if action == "stop" {
		cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Stop without asking")
	}
	return cmd
}

func (s *dbSpec) newRotatePasswordCmd() *cobra.Command {
	var yes, reveal bool
	cmd := &cobra.Command{
		Use:           s.use("rotate-password"),
		Short:         "Give a database or cache a new password",
		Long:          s.rotateLong + s.help,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          s.argsValidator(),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.resolve(cmd, args)
			if err != nil {
				return err
			}
			found := t.item
			if isStorage(found.Type) {
				return exit.New(exit.CodeUsage, fmt.Sprintf("%q is storage and has no password", found.Name))
			}
			a, err := t.ops.Get(t.ctx, found.UUID)
			if err != nil {
				return err
			}
			key := "its connection variable"
			if a.Var != nil && a.Var.Key != "" {
				key = a.Var.Key
			}
			items := []string{"the old password stops working", fmt.Sprintf("the app keeps the old password in %s until you update it", key)}
			if t.app == nil {
				items[1] = "apps that use it keep the old password until you update their variables"
			}
			if err := confirmDestructive(cmd, t.client, s.interactive, yes, destructive{
				verb: "rotate", what: fmt.Sprintf("the password of %s %q", s.noun, a.Name), prep: t.prep, target: t.owner, items: items,
			}); err != nil {
				return err
			}
			_, pw, err := t.ops.RotatePassword(t.ctx, a.UUID)
			if err != nil {
				return maybeDone(err, "rotated", t.getHint(a.Name))
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Rotated the password of %s %q.\n", s.noun, a.Name)
			if reveal && pw != "" {
				fmt.Fprintf(out, "New password: %s\n", pw)
			} else {
				fmt.Fprintf(out, "Show it with: %s --reveal\n", t.getHint(a.Name))
			}
			if t.app == nil {
				fmt.Fprintln(out, "Apps that use it still have the old password. Put the new one in their variables, then restart them.")
				return nil
			}
			fmt.Fprintf(out, "The app still has the old password in %s. Put the new one in it, then restart the app:\n", key)
			if a.Var != nil && a.Var.Key != "" {
				fmt.Fprintf(out, "  lyngbak vars set %s --app %s   (reads the new URL from stdin)\n", a.Var.Key, t.app.Name)
			}
			fmt.Fprintf(out, "  lyngbak apps restart %s\n", t.app.Name)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Rotate without asking")
	cmd.Flags().BoolVar(&reveal, "reveal", false, "Print the new password")
	return cmd
}

// replicaNames lists the read replicas of a: those it reports and those
// among its siblings that name it as their primary.
func replicaNames(a api.Addon, siblings []api.Addon) []string {
	seen := map[string]bool{}
	var names []string
	add := func(name string) {
		if name != "" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	for _, r := range a.Replicas {
		add(r.Name)
	}
	for _, o := range siblings {
		if o.UUID != a.UUID && strings.EqualFold(deref(o.PrimaryAddonUUID), a.UUID) {
			add(o.Name)
		}
	}
	return names
}

// matchDB finds the item named ident: the UUID or name exactly, then the
// label ignoring case. Without a single match it returns the label
// matches, none or more than one.
func matchDB(items []api.Addon, ident string) (api.Addon, bool, []api.Addon) {
	for _, a := range items {
		if strings.EqualFold(a.UUID, ident) || a.Name == ident {
			return a, true, nil
		}
	}
	var byLabel []api.Addon
	for _, a := range items {
		if strings.EqualFold(a.Label, ident) {
			byLabel = append(byLabel, a)
		}
	}
	if len(byLabel) == 1 {
		return byLabel[0], true, nil
	}
	return api.Addon{}, false, byLabel
}

func addonCPU(a api.Addon) string {
	if a.CPUSize == nil {
		return "-"
	}
	return formatCPU(*a.CPUSize)
}

func addonRAM(a api.Addon) string {
	if a.RAMSize == nil {
		return "-"
	}
	return formatMiB(*a.RAMSize)
}

func addonDisk(a api.Addon) string {
	if a.DiskSize == nil {
		return "-"
	}
	return formatGiB(*a.DiskSize)
}

// requirePostgresPrimary refuses, before the action's request, an item
// that is not a PostgreSQL primary: the backup, restore and reset
// endpoints take nothing else.
func (s *dbSpec) requirePostgresPrimary(a api.Addon, action string) error {
	if a.Type != "postgres" {
		return exit.New(exit.CodeUsage, fmt.Sprintf(s.w("%s is only for PostgreSQL add-ons; %q is %s"), action, a.Name, a.Type))
	}
	if a.IsReplica() {
		return exit.New(exit.CodeUsage, fmt.Sprintf("%s is not available for read replicas; %q is a replica", action, a.Name))
	}
	return nil
}

func (s *dbSpec) newBackupsCmd() *cobra.Command {
	return withJSON(&cobra.Command{
		Use:   s.use("backups"),
		Short: s.w("Show a PostgreSQL add-on's backups and schedule"),
		Long: s.w("Show whether automatic backups are on, their schedule, the recovery window\n"+
			"and the list of backups of a PostgreSQL add-on. Turn backups on or off and\n"+
			"change the schedule with `addons update --backups/--no-backups\n"+
			"--backup-schedule`.\n\n") + s.help,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          s.argsValidator(),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.resolve(cmd, args)
			if err != nil {
				return err
			}
			if err := s.requirePostgresPrimary(t.item, "backups"); err != nil {
				return err
			}
			b, err := t.ops.Backups(t.ctx, t.item.UUID)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, b)
			}
			return printBackups(cmd.OutOrStdout(), t.item, *b)
		},
	})
}

func printBackups(w io.Writer, a api.Addon, b api.AddonBackups) error {
	row := func(k, v string) { fmt.Fprintf(w, "%-15s %s\n", k+":", v) }
	state := onOff(b.BackupEnabled)
	if b.BackupActive != nil && *b.BackupActive != b.BackupEnabled {
		state += " (the cluster has not applied it yet)"
	}
	row("Backups", state)
	schedule := dash(deref(a.ScheduledBackup))
	if last := b.LastScheduleTime(); last != "" {
		schedule += ", last run " + last
	}
	row("Schedule", schedule)
	if p := b.FirstRecoverabilityPoint(); p != "" {
		row("Recoverable to", p+" or later")
	}
	if l := b.LastSuccessfulBackup(); l != "" {
		row("Last backup", l)
	}
	if len(b.Backups) == 0 {
		fmt.Fprintln(w, "No backups yet.")
		return nil
	}
	tbl := output.NewTable([]string{"name", "started", "age", "status"})
	for _, bk := range b.Backups {
		tbl.Row(dash(string(bk.Name)), dash(string(bk.StartedAt)), dash(string(bk.Age)), dash(string(bk.Status)))
	}
	return tbl.Render(w)
}

func (s *dbSpec) newRestoreCmd() *cobra.Command {
	var backup, at string
	var toNew, yes bool
	cmd := &cobra.Command{
		Use:   s.use("restore") + " (--backup B | --time RFC3339)",
		Short: s.w("Restore a PostgreSQL add-on from a backup or a point in time"),
		Long: s.w("Restore a PostgreSQL add-on from a named backup (--backup, see `addons\n"+
			"backups`) or to a point in time (--time, RFC 3339, e.g. 2026-11-29T10:00:00Z).\n\n"+
			"By default the restore replaces the add-on's current data: you are asked to\n"+
			"type the add-on's name. With --to-new-cluster it restores into a new cluster\n"+
			"and keeps the current data; you are asked y/N, and on Usage Billing shown the\n"+
			"new cluster's price at the primary's size. --yes skips either prompt\n"+
			"(required without a terminal).\n\n") + s.help,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          s.argsValidator(),
		RunE: func(cmd *cobra.Command, args []string) error {
			backup, at = strings.TrimSpace(backup), strings.TrimSpace(at)
			if (backup == "") == (at == "") {
				return exit.New(exit.CodeUsage, "pass one of --backup NAME or --time RFC3339")
			}
			if at != "" {
				if _, err := time.Parse(time.RFC3339, at); err != nil {
					return exit.New(exit.CodeUsage, fmt.Sprintf("--time %q is not an RFC 3339 time, e.g. 2026-11-29T10:00:00Z", at))
				}
			}
			t, err := s.resolve(cmd, args)
			if err != nil {
				return err
			}
			a := t.item
			if err := s.requirePostgresPrimary(a, "restore"); err != nil {
				return err
			}
			from := "backup " + backup
			if at != "" {
				from = "its state at " + at
			}
			act := destructive{verb: "restore", what: fmt.Sprintf("%s %q", s.noun, a.Name), prep: t.prep, target: t.owner}
			if toNew {
				act.items = []string{"from " + from, "into a new cluster; the current data is kept"}
				if t.billing == "pay_per_use" {
					err = t.confirmNewCluster(cmd, act, yes)
				} else {
					err = confirmDestructive(cmd, t.client, s.interactive, yes, act)
				}
			} else {
				act.items = []string{"from " + from, "replaces all current data; changes made since then are lost", "apps using it lose their connection while it restores"}
				err = t.confirmTyped(cmd, yes, act)
			}
			if err != nil {
				return err
			}
			msg, err := t.ops.Restore(t.ctx, a.UUID, api.RestoreAddonRequest{BackupName: backup, TargetTime: at, ToNewCluster: toNew})
			if err != nil {
				return maybeDone(err, "started", t.listHint)
			}
			if msg == "" {
				msg = "Restore started."
			}
			fmt.Fprintf(cmd.OutOrStdout(), s.w("Add-on %q: %s\nCheck its state with: %s\n"), a.Name, msg, t.listHint)
			return nil
		},
	}
	cmd.Flags().StringVar(&backup, "backup", "", s.w("Name of the backup to restore (see: lyngbak addons backups)"))
	cmd.Flags().StringVar(&at, "time", "", "Point in time to restore to, RFC 3339")
	cmd.Flags().BoolVar(&toNew, "to-new-cluster", false, "Restore into a new cluster and keep the current data")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Restore without the confirmation prompt")
	return cmd
}

// confirmNewCluster prices a restore into a new cluster on Usage Billing:
// the new cluster runs at the primary's size and instance count.
func (t *dbTarget) confirmNewCluster(cmd *cobra.Command, act destructive, yes bool) error {
	a := t.item
	sizes, err := t.client.ListUsageSizes(t.ctx, "", "postgres")
	if err != nil {
		return err
	}
	n := a.Instances()
	price := "at the primary's size, " + priceNotAvailable
	if size, ok := sizeOf(sizes, a, ""); ok {
		price = fmt.Sprintf("at the primary's size %s%s, %s", size.ID, instancesNote(n), monthlyPrice(size, n))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "About to %s %s %s %s in workspace %s:\n", act.verb, act.what, act.prep, act.target, boundWorkspaceLabel(t.client))
	for _, item := range act.items {
		fmt.Fprintf(&b, "  %s\n", item)
	}
	fmt.Fprintf(&b, "The new cluster is billed on Usage Billing %s.", price)
	return confirmSpend(b.String(), "Restore into a new cluster?", yes, t.spec.interactive, cmd.InOrStdin(), cmd.ErrOrStderr())
}

func (s *dbSpec) newResetCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   s.use("reset"),
		Short: s.w("Erase every table of a PostgreSQL add-on"),
		Long: s.w("Drop all data in a PostgreSQL add-on; the database, its user and password\n"+
			"stay. This cannot be undone. You are asked to type the add-on's name; --yes\n"+
			"skips the prompt (required without a terminal).\n\n") + s.help,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          s.argsValidator(),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.resolve(cmd, args)
			if err != nil {
				return err
			}
			a := t.item
			if err := s.requirePostgresPrimary(a, "reset"); err != nil {
				return err
			}
			if err := t.confirmTyped(cmd, yes, destructive{
				verb: "reset", what: fmt.Sprintf("%s %q", s.noun, a.Name), prep: t.prep, target: t.owner,
				items: []string{"erases every table and all data; this cannot be undone", "the database, user and password stay"},
			}); err != nil {
				return err
			}
			msg, err := t.ops.Reset(t.ctx, a.UUID)
			if err != nil {
				return maybeDone(err, "reset", t.listHint)
			}
			if msg == "" {
				msg = "Reset started."
			}
			fmt.Fprintf(cmd.OutOrStdout(), s.w("Add-on %q: %s\n"), a.Name, msg)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Reset without the confirmation prompt")
	return cmd
}

func (s *dbSpec) newReplicaCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:           "replica",
		Short:         s.w("Manage read replicas of a PostgreSQL add-on"),
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
	}
	cmd.AddCommand(s.newReplicaCreateCmd())
	return cmd
}

func (s *dbSpec) newReplicaCreateCmd() *cobra.Command {
	var size string
	var cpu, ram float64
	var yes bool
	cmd := &cobra.Command{
		Use:   s.use("create"),
		Short: s.w("Create a read replica of a PostgreSQL add-on"),
		Long: s.w("Create a read replica of the PostgreSQL add-on NAME. It runs where its\n"+
			"primary runs, shares its credentials and public access, and by default\n"+
			"takes its size: --size on Usage Billing (the price is shown and confirmed;\n"+
			"--yes skips the prompt, required without a terminal), --cpu/--ram (MiB) on a\n"+
			"compute. Promote it to a standalone database with `addons promote`.\n\n") + s.help,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          s.argsValidator(),
		RunE: func(cmd *cobra.Command, args []string) error {
			changed := cmd.Flags().Changed
			var req api.CreateReplicaRequest
			if changed("size") && (changed("cpu") || changed("ram")) {
				return exit.New(exit.CodeUsage, "--size and --cpu/--ram are alternatives; --size on Usage Billing, --cpu/--ram on a compute")
			}
			if changed("cpu") {
				if cpu <= 0 {
					return exit.New(exit.CodeUsage, "--cpu must be greater than 0")
				}
				req.CPUSize = &cpu
			}
			if changed("ram") {
				if ram <= 0 || ram != float64(int(ram)) {
					return exit.New(exit.CodeUsage, "--ram for a replica is a whole number of MiB greater than 0")
				}
				r := int(ram)
				req.RAMSize = &r
			}
			req.Size = strings.TrimSpace(size)
			t, err := s.resolve(cmd, args)
			if err != nil {
				return err
			}
			a := t.item
			if a.Type != "postgres" {
				return exit.New(exit.CodeUsage, fmt.Sprintf(s.w("read replicas are only for PostgreSQL add-ons; %q is %s"), a.Name, a.Type))
			}
			if a.IsReplica() {
				return exit.New(exit.CodeUsage, fmt.Sprintf("%q is a replica; create the replica of its primary instead", a.Name))
			}
			if err := t.confirmReplica(cmd, req, yes); err != nil {
				return err
			}
			r, err := t.ops.CreateReplica(t.ctx, a.UUID, req)
			if err != nil {
				return maybeDone(err, "created", t.listHint)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Created replica %q of %s %q (state: %s).\n", r.Name, s.noun, a.Name, dash(r.State))
			return nil
		},
	}
	cmd.Flags().StringVar(&size, "size", "", "Usage Billing size (default: the primary's)")
	cmd.Flags().Float64Var(&cpu, "cpu", 0, "CPU cores, on a compute (default: the primary's)")
	cmd.Flags().Float64Var(&ram, "ram", 0, "RAM in MiB, on a compute (default: the primary's)")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Create without the price confirmation")
	return cmd
}

// confirmReplica checks the sizing against the billing and, on Usage
// Billing, shows the replica's price and asks.
func (t *dbTarget) confirmReplica(cmd *cobra.Command, req api.CreateReplicaRequest, yes bool) error {
	a := t.item
	if !usageBilling(t.billing) {
		if req.Size != "" {
			return exit.New(exit.CodeUsage, fmt.Sprintf("%s runs on compute %s; size the replica with --cpu and --ram, not --size", t.subject, t.compute))
		}
		return nil
	}
	if req.CPUSize != nil || req.RAMSize != nil {
		return exit.New(exit.CodeUsage, fmt.Sprintf("%s is on Usage Billing; size the replica with --size (see: lyngbak sizes), not --cpu/--ram", t.subject))
	}
	if t.billing != "pay_per_use" {
		return nil
	}
	sizes, err := t.client.ListUsageSizes(t.ctx, "", "postgres")
	if err != nil {
		return err
	}
	var size api.UsageSize
	var ok bool
	if req.Size != "" {
		if size, ok = findPaidSize(sizes, req.Size); !ok {
			return exit.New(exit.CodeUsage, fmt.Sprintf("unknown size %q; available sizes: %s; see: lyngbak sizes", req.Size, strings.Join(paidSizeIDs(sizes), ", ")))
		}
	} else {
		size, ok = sizeOf(sizes, a, "")
	}
	price := "at the primary's size, " + priceNotAvailable
	if ok {
		price = fmt.Sprintf("at %s (%s CPU, %s), %s", size.ID, formatCPU(size.CPU), formatMiB(float64(size.RAMMB)), monthlyPrice(size, 1))
	}
	summary := fmt.Sprintf("About to create a read replica of %q%s on Usage Billing %s.", a.Name, t.forWhat, price)
	return confirmSpend(summary, "Create this replica?", yes, t.spec.interactive, cmd.InOrStdin(), cmd.ErrOrStderr())
}

func (s *dbSpec) newPromoteCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   s.use("promote"),
		Short: "Promote a read replica to a standalone database",
		Long: "Make the read replica NAME a standalone PostgreSQL database. It stops\n" +
			"receiving changes from its primary; this cannot be undone. Asks for\n" +
			"confirmation; --yes skips the prompt (required without a terminal).\n\n" + s.help,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          s.argsValidator(),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.resolve(cmd, args)
			if err != nil {
				return err
			}
			a := t.item
			if a.Type != "postgres" || !a.IsReplica() {
				return exit.New(exit.CodeUsage, fmt.Sprintf("%q is not a PostgreSQL read replica; only a replica can be promoted", a.Name))
			}
			items := []string{"it stops receiving changes from its primary; this cannot be undone"}
			if p := deref(a.PrimaryAddonUUID); p != "" {
				items = append([]string{"primary: " + p}, items...)
			}
			if err := confirmDestructive(cmd, t.client, s.interactive, yes, destructive{
				verb: "promote", what: fmt.Sprintf("replica %q", a.Name), prep: t.prep, target: t.owner, items: items,
			}); err != nil {
				return err
			}
			msg, err := t.ops.Promote(t.ctx, a.UUID)
			if err != nil {
				return maybeDone(err, "promoted", t.getHint(a.Name))
			}
			fmt.Fprintf(cmd.OutOrStdout(), s.w("Add-on %q: %s\n"), a.Name, dash(msg))
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Promote without asking")
	return cmd
}

func (s *dbSpec) newPromoteExternalCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:   s.use("promote-external"),
		Short: "Promote an external replica to an independent database",
		Long: "Make the external replica NAME an independent PostgreSQL database: it\n" +
			"disconnects from the source outside Lyngbak; this cannot be undone. Asks for\n" +
			"confirmation; --yes skips the prompt (required without a terminal).\n\n" + s.help,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          s.argsValidator(),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := s.resolve(cmd, args)
			if err != nil {
				return err
			}
			a := t.item
			if a.Type != "postgres" || !a.IsExternalReplica() {
				return exit.New(exit.CodeUsage, fmt.Sprintf("%q is not a PostgreSQL external replica", a.Name))
			}
			if err := confirmDestructive(cmd, t.client, s.interactive, yes, destructive{
				verb: "promote", what: fmt.Sprintf("external replica %q", a.Name), prep: t.prep, target: t.owner,
				items: []string{"it disconnects from the external source; this cannot be undone"},
			}); err != nil {
				return err
			}
			msg, err := t.ops.PromoteExternal(t.ctx, a.UUID)
			if err != nil {
				return maybeDone(err, "promoted", t.getHint(a.Name))
			}
			fmt.Fprintf(cmd.OutOrStdout(), s.w("Add-on %q: %s\n"), a.Name, dash(msg))
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Promote without asking")
	return cmd
}

// sharedCommands are the subcommands add-ons and services have in common
// besides list and create.
func (s *dbSpec) sharedCommands() []*cobra.Command {
	return []*cobra.Command{
		s.newGetCmd(), s.newUpdateCmd(), s.newDeleteCmd(),
		s.newStateCmd("start"), s.newStateCmd("stop"), s.newStateCmd("restart"),
		s.newRotatePasswordCmd(),
		s.newDBLogsCmd(), s.newBackupsCmd(), s.newRestoreCmd(), s.newResetCmd(),
		s.newReplicaCmd(), s.newPromoteCmd(), s.newPromoteExternalCmd(),
	}
}

func (s *dbSpec) newDBLogsCmd() *cobra.Command {
	var tail int
	var before string
	var timestamps bool
	cmd := withJSON(&cobra.Command{
		Use:   s.use("logs"),
		Short: s.w("Show an add-on's recent logs"),
		Long: s.w("Print the logs of every instance of an add-on (each PostgreSQL instance of\n"+
			"a cluster, for example) from the 24 hours ending at --before (default now),\n"+
			"oldest first, and exit. A read replica is an add-on of its own: name the\n"+
			"replica to read its logs.\n\n") + s.help,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          s.argsValidator(),
		RunE: func(cmd *cobra.Command, args []string) error {
			if tail < 1 || tail > api.MaxLogLines {
				return exit.New(exit.CodeUsage, fmt.Sprintf("invalid --tail %d; use 1 to %d", tail, api.MaxLogLines))
			}
			var at time.Time
			if before != "" {
				var err error
				if at, err = time.Parse(time.RFC3339, before); err != nil {
					return exit.New(exit.CodeUsage, "invalid --before "+before+"; use an RFC3339 time like 2026-12-14T10:00:00Z")
				}
			}
			if !cmd.Flags().Changed("timestamps") {
				timestamps = isTerminalWriter(cmd.OutOrStdout())
			}
			t, err := s.resolve(cmd, args)
			if err != nil {
				return err
			}
			stored, err := t.ops.Logs(t.ctx, t.item.UUID, tail, at)
			if err != nil {
				return err
			}
			lines := stored.Lines
			if stored.StorageOff {
				printLogsNotStored(cmd.ErrOrStderr(), t.item.Name)
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, lines)
			}
			if stored.StorageOff {
				return nil
			}
			if len(lines) == 0 {
				fmt.Fprintf(cmd.ErrOrStderr(), "No logs for %q in that window, or the log store could not be reached.\n", t.item.Name)
				return nil
			}
			out := cmd.OutOrStdout()
			for _, l := range lines {
				if timestamps {
					fmt.Fprintf(out, "%s %s\n", ui.Dim(out, l.At.Format(time.RFC3339)), l.Message)
				} else {
					fmt.Fprintln(out, l.Message)
				}
			}
			return nil
		},
	})
	cmd.Flags().IntVarP(&tail, "tail", "n", 100, fmt.Sprintf("Number of lines, at most %d", api.MaxLogLines))
	cmd.Flags().StringVar(&before, "before", "", "End of the 24-hour window, an RFC3339 time (default now)")
	cmd.Flags().BoolVarP(&timestamps, "timestamps", "t", false, "Prepend each line with its timestamp (default on in a terminal)")
	return cmd
}
