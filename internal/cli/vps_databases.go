// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package cli

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

func (s *vpsSession) database(ident string) (api.VPSDatabase, error) {
	ds, err := s.client.ListVPSDatabases(s.ctx, "", "")
	if err != nil {
		return api.VPSDatabase{}, err
	}
	return pickOne(ds, ident, "database", "lyngbak vps databases", s.workspace(),
		func(db api.VPSDatabase) string { return db.UUID }, func(db api.VPSDatabase) []string { return []string{db.Label, db.Name} })
}

func (s *vpsSession) databaseSnapshot(ident string) (api.VPSDatabaseSnapshot, error) {
	ss, err := s.client.ListVPSDatabaseSnapshots(s.ctx, "")
	if err != nil {
		return api.VPSDatabaseSnapshot{}, err
	}
	return pickOne(ss, ident, "database snapshot", "lyngbak vps databases snapshots", s.workspace(),
		func(sn api.VPSDatabaseSnapshot) string { return sn.UUID }, func(sn api.VPSDatabaseSnapshot) []string { return []string{sn.Label} })
}

func engineName(engine string) string {
	if engine == "valkey" {
		return "Valkey cache"
	}
	return "PostgreSQL database"
}

func (d vpsDeps) newDatabasesCmd() *cobra.Command {
	var project, engine string
	list := func(cmd *cobra.Command, args []string) error { return d.listDatabases(cmd, project, engine) }
	cmd := withJSON(vpsCommand("databases", "Manage PostgreSQL databases and Valkey caches in the VPS network",
		"PostgreSQL databases and Valkey caches that live in the workspace's VPS\n"+
			"network, in a region where it already has a machine. Billed by the second on\n"+
			"Usage Billing, each copy and the disk. Without a subcommand, lists them.",
		cobra.NoArgs, list))
	cmd.Aliases = []string{"database", "db"}
	ls := withJSON(vpsCommand("list", "List the databases and caches", "List the live databases and caches, newest first.", cobra.NoArgs, list))
	ls.Aliases = []string{"ls"}
	for _, c := range []*cobra.Command{cmd, ls} {
		c.Flags().StringVar(&project, "project", "", "Only those of this project (name or UUID)")
		c.Flags().StringVar(&engine, "engine", "", "postgres or valkey")
	}
	cmd.AddCommand(ls, d.newDatabaseGetCmd(), d.newDatabaseCreateCmd(), d.newDatabaseVersionsCmd(), d.newDatabaseRestoreCmd(),
		d.newDatabaseUpdateCmd(), d.newDatabaseDeleteCmd(), d.newDatabaseActCmd("start", "Start a stopped PostgreSQL database", false),
		d.newDatabaseActCmd("stop", "Stop a running PostgreSQL database; its disk stays billed", true),
		d.newDatabaseActCmd("restart", "Restart a PostgreSQL database, or move a cache's writes to another instance", true),
		d.newDatabaseResizeCmd(), d.newDatabaseBackupsCmd(), d.newDatabasePasswordCmd(), d.newDatabaseUpgradeCmd(), d.newDatabaseSnapshotsCmd())
	return cmd
}

func (d vpsDeps) listDatabases(cmd *cobra.Command, project, engine string) error {
	s, err := d.session(cmd)
	if err != nil {
		return err
	}
	pid, err := s.projectID(project)
	if err != nil {
		return err
	}
	ds, err := s.client.ListVPSDatabases(s.ctx, pid, engine)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, nonNil(ds))
	}
	out := cmd.OutOrStdout()
	if len(ds) == 0 {
		fmt.Fprintf(out, "No databases in workspace %s; make one with: lyngbak vps databases create LABEL --engine postgres --version VERSION --region REGION --size SIZE --disk GB\n", s.workspace())
		return nil
	}
	tbl := output.NewTable([]string{"label", "engine", "state", "size", "region", "copies"})
	for _, db := range ds {
		tbl.Row(db.Label, db.Engine+" "+db.EngineVersion, db.State, db.Size, dash(db.RegionCode), fmt.Sprint(copiesOf(db)))
	}
	return tbl.Render(out)
}

func copiesOf(db api.VPSDatabase) int {
	if db.Engine == "valkey" {
		return max(db.Nodes, 1)
	}
	if db.Standby {
		return 2
	}
	return 1
}

func (d vpsDeps) newDatabaseGetCmd() *cobra.Command {
	var reveal bool
	cmd := withJSON(vpsCommand("get DATABASE", "Show a database or cache with how to connect",
		"Show a database or cache, with its host, port and, where it has them, its user\nand password. The password is masked unless --reveal.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			found, err := s.database(args[0])
			if err != nil {
				return err
			}
			db, err := s.client.GetVPSDatabase(s.ctx, found.UUID)
			if err != nil {
				return err
			}
			if c := db.Connection; c != nil {
				c.Password, c.ConnectionURL = hideSecret(c.Password, reveal), hideSecret(c.ConnectionURL, reveal)
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, db)
			}
			printDatabase(cmd.OutOrStdout(), *db)
			return nil
		}))
	cmd.Flags().BoolVar(&reveal, "reveal", false, "Show the password and connection URL")
	return cmd
}

func printDatabase(w io.Writer, db api.VPSDatabase) {
	row := func(k, val string) { fmt.Fprintf(w, "%-12s %s\n", k+":", val) }
	row("Label", db.Label)
	row("UUID", db.UUID)
	row("Engine", db.Engine+" "+db.EngineVersion)
	row("State", databaseState(db))
	row("Size", db.Size)
	row("Region", dash(db.RegionCode))
	if db.Engine == "valkey" {
		row("Instances", fmt.Sprint(db.Nodes))
		row("TLS", onOff(db.TLS))
	} else {
		row("Disk", optInt(db.DiskGB)+" GB")
		row("Standby", onOff(db.Standby))
		row("Backups", fmt.Sprintf("%s days, at %s:00 UTC", optInt(db.BackupDays), optInt(db.BackupHour)))
	}
	if len(db.Pending) > 0 {
		var parts []string
		for k, v := range db.Pending {
			parts = append(parts, fmt.Sprintf("%s %v", k, v))
		}
		row("Waiting", strings.Join(parts, ", ")+" (maintenance window)")
	}
	if db.MonthCents != nil {
		row("Month", formatCents(*db.MonthCents))
	}
	if db.Message != "" {
		row("Message", db.Message)
	}
	if c := db.Connection; c != nil {
		row("Host", dash(c.Host))
		if c.ReaderHost != "" {
			row("Reader host", c.ReaderHost)
		}
		row("Port", optInt(c.Port))
		if c.Database != "" {
			row("Database", c.Database)
			row("User", c.Username)
		}
		if c.Password != "" {
			row("Password", c.Password.Reveal())
		}
		row("URL", dash(c.ConnectionURL.Reveal()))
	}
	row("Created", formatTimestamp(db.CreatedAt))
}

func (d vpsDeps) newDatabaseVersionsCmd() *cobra.Command {
	var engine, region string
	cmd := withJSON(vpsCommand("versions", "List the versions a database or cache can be made with",
		"List the versions the database service offers in a region, newest first;\nempty while the workspace has no VPS network there.",
		cobra.NoArgs, func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			vs, err := s.client.ListVPSDatabaseVersions(s.ctx, engine, region)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, nonNil(vs))
			}
			if len(vs) == 0 {
				fmt.Fprintf(cmd.OutOrStdout(), "No versions in %s; it comes with the first machine there.\n", region)
				return nil
			}
			fmt.Fprintln(cmd.OutOrStdout(), strings.Join(vs, "\n"))
			return nil
		}))
	cmd.Flags().StringVar(&engine, "engine", "", "postgres or valkey (required)")
	cmd.Flags().StringVar(&region, "region", "", "Region code (required)")
	_ = cmd.MarkFlagRequired("engine")
	_ = cmd.MarkFlagRequired("region")
	return cmd
}

func (d vpsDeps) newDatabaseCreateCmd() *cobra.Command {
	var req api.CreateVPSDatabaseRequest
	var project string
	var backupDays int
	var noTLS, yes bool
	cmd := vpsCommand("create LABEL", "Make a database or cache",
		"Make a PostgreSQL database (--engine postgres, with --disk GB) or a Valkey\n"+
			"cache (--engine valkey) in a region where the workspace has a machine.\n"+
			"--version from: lyngbak vps databases versions. A standby is a second copy,\n"+
			"billed as one.\n\nBilled by the second on Usage Billing. Asks first; --yes skips the prompt.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			if req.Engine == "postgres" && req.DiskGB == 0 {
				return exit.New(exit.CodeUsage, "a PostgreSQL database needs --disk GB, 20 to 6144")
			}
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			req.Label = args[0]
			if req.ProjectID, err = s.projectID(project); err != nil {
				return err
			}
			if cmd.Flags().Changed("backup-days") {
				req.BackupDays = &backupDays
			}
			if noTLS {
				off := false
				req.TLS = &off
			}
			if _, err := s.size(req.Size); err != nil {
				return err
			}
			what := fmt.Sprintf("%s %q %s at %s in %s", engineName(req.Engine), req.Label, req.EngineVersion, req.Size, req.RegionCode)
			switch {
			case req.Engine == "valkey":
				what += ", " + count(max(req.Nodes, 1), "instance", "instances")
			case req.Standby:
				what += fmt.Sprintf(" with a standby, %d GB disk", req.DiskGB)
			default:
				what += fmt.Sprintf(", %d GB disk", req.DiskGB)
			}
			summary := "About to make " + what + ", each copy and the disk billed by the second on Usage Billing."
			if err := confirmSpend(summary, "Make it?", yes, d.interactive, cmd.InOrStdin(), cmd.ErrOrStderr()); err != nil {
				return err
			}
			db, err := s.client.CreateVPSDatabase(s.ctx, req)
			if err != nil {
				return maybeDone(err, "made", "lyngbak vps databases")
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s %s is %s; follow it with: lyngbak vps databases get %s\n", engineName(db.Engine), db.Label, db.State, db.UUID)
			return nil
		})
	f := cmd.Flags()
	f.StringVar(&req.Engine, "engine", "", "postgres or valkey (required)")
	f.StringVar(&req.EngineVersion, "version", "", "Version (see: lyngbak vps databases versions) (required)")
	f.StringVar(&req.RegionCode, "region", "", "Region code (required)")
	f.StringVar(&req.Size, "size", "", "Size code (see: lyngbak vps sizes) (required)")
	f.StringVar(&project, "project", "", "Project (name or UUID)")
	f.IntVar(&req.DiskGB, "disk", 0, "PostgreSQL: disk in GB, 20 to 6144")
	f.BoolVar(&req.Standby, "standby", false, "PostgreSQL: a standby copy")
	f.IntVar(&backupDays, "backup-days", 7, "PostgreSQL: days backups are kept, 0 to 35")
	f.IntVar(&req.Nodes, "instances", 0, "Valkey: instances, 1 to 6")
	f.BoolVar(&noTLS, "no-tls", false, "Valkey: no TLS and no password")
	f.BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	for _, name := range []string{"engine", "version", "region", "size"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}

func (d vpsDeps) newDatabaseRestoreCmd() *cobra.Command {
	var from, moment, snapshot, project string
	var noProject, yes bool
	cmd := vpsCommand("restore LABEL", "Make a database or cache from a backup or a snapshot",
		"Make a new one with the source's size, disk and settings: from a PostgreSQL\n"+
			"database's backups (--from DATABASE, at its latest moment or --at a time in\n"+
			"its restore window), or from a database snapshot (--snapshot).\n\n"+
			"Billed by the second on Usage Billing. Asks first; --yes skips the prompt.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			if (from == "") == (snapshot == "") {
				return exit.New(exit.CodeUsage, "pass one of --from DATABASE or --snapshot SNAPSHOT")
			}
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			req := api.RestoreVPSDatabaseRequest{Label: args[0]}
			if req.ProjectID, err = s.projectChange(cmd, project, noProject); err != nil {
				return err
			}
			var source string
			if from != "" {
				db, err := s.database(from)
				if err != nil {
					return err
				}
				req.DatabaseID, req.Point, source = db.UUID, "latest", fmt.Sprintf("the latest backup of %q", db.Label)
				if moment != "" {
					req.Point, req.Moment, source = "moment", moment, fmt.Sprintf("the backups of %q at %s", db.Label, moment)
				}
			} else {
				sn, err := s.databaseSnapshot(snapshot)
				if err != nil {
					return err
				}
				req.SnapshotID, req.Point, source = sn.UUID, "snapshot", fmt.Sprintf("snapshot %q", sn.Label)
			}
			summary := fmt.Sprintf("About to make %q from %s, with its size and disk, billed by the second on Usage Billing.", req.Label, source)
			if err := confirmSpend(summary, "Restore it?", yes, d.interactive, cmd.InOrStdin(), cmd.ErrOrStderr()); err != nil {
				return err
			}
			db, err := s.client.RestoreVPSDatabase(s.ctx, req)
			if err != nil {
				return maybeDone(err, "made", "lyngbak vps databases")
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s %s is %s\n", engineName(db.Engine), db.Label, db.State)
			return nil
		})
	f := cmd.Flags()
	f.StringVar(&from, "from", "", "PostgreSQL database whose backups to restore (UUID or label)")
	f.StringVar(&moment, "at", "", "With --from: a time between its first_restorable_at and latest_restorable_at")
	f.StringVar(&snapshot, "snapshot", "", "Database snapshot to restore (UUID or label)")
	f.StringVar(&project, "project", "", "Project (name or UUID); the source's when left out")
	f.BoolVar(&noProject, "no-project", false, "In no project")
	f.BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func (d vpsDeps) newDatabaseUpdateCmd() *cobra.Command {
	var label, project string
	var noProject bool
	cmd := vpsCommand("update DATABASE", "Rename a database or move it to another project",
		"Change its label, or move it to another project (--project) or out of any\n(--no-project); moving it takes services:manage.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			req := api.UpdateLabelProject{}
			if cmd.Flags().Changed("label") {
				req.Label = &label
			}
			if req.ProjectID, err = s.projectChange(cmd, project, noProject); err != nil {
				return err
			}
			if req.Label == nil && req.ProjectID == nil {
				return exit.New(exit.CodeUsage, "nothing to change; pass --label, --project or --no-project")
			}
			db, err := s.database(args[0])
			if err != nil {
				return err
			}
			got, err := s.client.DatabaseChange(s.ctx, http.MethodPut, db.UUID, "", req)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Updated %s\n", got.Label)
			return nil
		})
	cmd.Flags().StringVar(&label, "label", "", "New label")
	cmd.Flags().StringVar(&project, "project", "", "Move it to this project (name or UUID)")
	cmd.Flags().BoolVar(&noProject, "no-project", false, "Take it out of its project")
	return cmd
}

func (d vpsDeps) newDatabaseDeleteCmd() *cobra.Command {
	var noSnapshot, yes bool
	cmd := vpsCommand("delete DATABASE", "Delete a database or cache",
		"Delete it and stop its billing. One that has run keeps a last snapshot, billed\nuntil deleted, unless --no-final-snapshot.\n\nAsks first; --yes skips the prompt (required without a terminal).",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			db, err := s.database(args[0])
			if err != nil {
				return err
			}
			kept := "a last snapshot is kept, billed until you delete it"
			if noSnapshot {
				kept = "no snapshot is kept: its data is gone for good"
			}
			if err := d.confirm(cmd, s, yes, "delete", fmt.Sprintf("%s %q", engineName(db.Engine), db.Label), kept); err != nil {
				return err
			}
			var final *bool
			if noSnapshot {
				off := false
				final = &off
			}
			if err := s.client.DeleteVPSDatabase(s.ctx, db.UUID, final); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleting %s\n", db.Label)
			return nil
		})
	cmd.Aliases = []string{"rm", "remove"}
	cmd.Flags().BoolVar(&noSnapshot, "no-final-snapshot", false, "Keep no last snapshot")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

// databaseAct resolves the database, asks when ask is set, sends one change
// and prints its new state.
func (d vpsDeps) databaseAct(cmd *cobra.Command, ident string, ask func(*vpsSession, api.VPSDatabase) error, method, sub string, body func(api.VPSDatabase) any, done string) error {
	s, err := d.session(cmd)
	if err != nil {
		return err
	}
	db, err := s.database(ident)
	if err != nil {
		return err
	}
	if ask != nil {
		if err := ask(s, db); err != nil {
			return err
		}
	}
	var in any
	if body != nil {
		in = body(db)
	}
	got, err := s.client.DatabaseChange(s.ctx, method, db.UUID, sub, in)
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s %s; it is %s\n", done, db.Label, got.State)
	return nil
}

func (d vpsDeps) newDatabaseActCmd(action, short string, ask bool) *cobra.Command {
	var yes bool
	long := short + "."
	if ask {
		long += "\n\nAsks first; --yes skips the prompt."
	}
	cmd := vpsCommand(action+" DATABASE", short, long, cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		var confirmFn func(*vpsSession, api.VPSDatabase) error
		if ask {
			confirmFn = func(s *vpsSession, db api.VPSDatabase) error {
				return d.confirm(cmd, s, yes, action, fmt.Sprintf("%s %q", engineName(db.Engine), db.Label), "connections to it are cut")
			}
		}
		return d.databaseAct(cmd, args[0], confirmFn, http.MethodPost, "/"+action, nil, map[string]string{"start": "Starting", "stop": "Stopping", "restart": "Restarting"}[action])
	})
	if ask {
		cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	}
	return cmd
}

func (d vpsDeps) newDatabaseResizeCmd() *cobra.Command {
	var size, standby string
	var disk, nodes int
	var later, yes bool
	cmd := vpsCommand("resize DATABASE", "Change a database's size, standby, disk or a cache's instances",
		"Change only what is given: a cache's --instances first, then --size (within\n"+
			"its line), --standby on|off and --disk GB, each its own change. The first\n"+
			"refusal stops the rest and the changes before it stay. --later applies a\n"+
			"size and a standby in the next maintenance window.\n\n"+
			"Billed by the second on Usage Billing. Asks first; --yes skips the prompt.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			req := api.ResizeVPSDatabaseRequest{Size: size, DiskGB: disk, Nodes: nodes}
			var changes []string
			if size != "" {
				changes = append(changes, "size "+size)
			}
			if cmd.Flags().Changed("standby") {
				on, err := parseOnOff(standby)
				if err != nil {
					return err
				}
				req.Standby = &on
				changes = append(changes, "standby "+onOff(on))
			}
			if disk > 0 {
				changes = append(changes, fmt.Sprintf("disk %d GB", disk))
			}
			if nodes > 0 {
				changes = append(changes, count(nodes, "instance", "instances"))
			}
			if len(changes) == 0 {
				return exit.New(exit.CodeUsage, "nothing to change; pass --size, --standby, --disk or --instances")
			}
			if later {
				now := false
				req.ApplyNow = &now
			}
			return d.databaseAct(cmd, args[0], func(s *vpsSession, db api.VPSDatabase) error {
				when := "now"
				if later {
					when = "in the next maintenance window"
				}
				summary := fmt.Sprintf("About to change %s %q to %s, %s, billed by the second on Usage Billing.",
					engineName(db.Engine), db.Label, strings.Join(changes, ", "), when)
				return confirmSpend(summary, "Change it?", yes, d.interactive, cmd.InOrStdin(), cmd.ErrOrStderr())
			}, http.MethodPut, "/size", func(api.VPSDatabase) any { return req }, "Changing")
		})
	f := cmd.Flags()
	f.StringVar(&size, "size", "", "Size code of the same line")
	f.StringVar(&standby, "standby", "", "PostgreSQL: on or off")
	f.IntVar(&disk, "disk", 0, "PostgreSQL: a larger disk in GB, at most 6144")
	f.IntVar(&nodes, "instances", 0, "Valkey: instances, 1 to 6")
	f.BoolVar(&later, "later", false, "Apply a size or a standby in the next maintenance window")
	f.BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func (d vpsDeps) newDatabaseBackupsCmd() *cobra.Command {
	var days, hour int
	cmd := vpsCommand("backups DATABASE", "Set how long PostgreSQL backups are kept and when they are taken",
		"Set --days backups are kept (0 to 35) and the --hour, UTC, they are taken at.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			return d.databaseAct(cmd, args[0], nil, http.MethodPut, "/backups", func(api.VPSDatabase) any {
				return map[string]int{"backup_days": days, "backup_hour": hour}
			}, "Changed the backups of")
		})
	cmd.Flags().IntVar(&days, "days", 0, "Days backups are kept, 0 to 35 (required)")
	cmd.Flags().IntVar(&hour, "hour", 0, "Hour, UTC, they are taken at, 0 to 23 (required)")
	_ = cmd.MarkFlagRequired("days")
	_ = cmd.MarkFlagRequired("hour")
	return cmd
}

func (d vpsDeps) newDatabasePasswordCmd() *cobra.Command {
	var reveal, yes bool
	cmd := vpsCommand("password DATABASE", "Give a PostgreSQL database a new password",
		"Set a new password; what connected with the old one has to connect again. A\n"+
			"cache keeps the password it was made with. Prints the new connection, masked\n"+
			"unless --reveal.\n\nAsks first; --yes skips the prompt.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			db, err := s.database(args[0])
			if err != nil {
				return err
			}
			if err := d.confirm(cmd, s, yes, "set a new password on", fmt.Sprintf("PostgreSQL database %q", db.Label), "what connects with the old one is refused"); err != nil {
				return err
			}
			got, err := s.client.DatabaseChange(s.ctx, http.MethodPost, db.UUID, "/password", nil)
			if err != nil {
				return err
			}
			if c := got.Connection; c != nil {
				c.Password, c.ConnectionURL = hideSecret(c.Password, reveal), hideSecret(c.ConnectionURL, reveal)
			}
			printDatabase(cmd.OutOrStdout(), *got)
			return nil
		})
	cmd.Flags().BoolVar(&reveal, "reveal", false, "Show the new password and connection URL")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func (d vpsDeps) newDatabaseUpgradeCmd() *cobra.Command {
	var version string
	var later, yes bool
	cmd := vpsCommand("upgrade DATABASE", "Move a cache to a newer Valkey version",
		"Move a Valkey cache to --version, now or --later in the next maintenance\nwindow. A PostgreSQL version does not change in place: restore into a new one.\n\nAsks first; --yes skips the prompt.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			return d.databaseAct(cmd, args[0], func(s *vpsSession, db api.VPSDatabase) error {
				return d.confirm(cmd, s, yes, "upgrade", fmt.Sprintf("Valkey cache %q from %s to %s", db.Label, db.EngineVersion, version), "it cannot go back")
			}, http.MethodPut, "/version", func(api.VPSDatabase) any {
				return map[string]any{"engine_version": version, "apply_now": !later}
			}, "Upgrading")
		})
	cmd.Flags().StringVar(&version, "version", "", "Version (see: lyngbak vps databases versions) (required)")
	cmd.Flags().BoolVar(&later, "later", false, "In the next maintenance window")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	_ = cmd.MarkFlagRequired("version")
	return cmd
}

func (d vpsDeps) newDatabaseSnapshotsCmd() *cobra.Command {
	var database string
	list := func(cmd *cobra.Command, args []string) error {
		s, err := d.session(cmd)
		if err != nil {
			return err
		}
		id := ""
		if database != "" {
			db, err := s.database(database)
			if err != nil {
				return err
			}
			id = db.UUID
		}
		ss, err := s.client.ListVPSDatabaseSnapshots(s.ctx, id)
		if err != nil {
			return err
		}
		if jsonOutput(cmd) {
			return printJSON(cmd, nonNil(ss))
		}
		out := cmd.OutOrStdout()
		if len(ss) == 0 {
			fmt.Fprintln(out, "No database snapshots; take one with: lyngbak vps databases snapshots create DATABASE")
			return nil
		}
		tbl := output.NewTable([]string{"label", "kind", "state", "engine", "of", "created"})
		for _, sn := range ss {
			tbl.Row(sn.Label, sn.Kind, sn.State, sn.Engine+" "+sn.EngineVersion, dash(sn.SourceLabel), formatTimestamp(sn.CreatedAt))
		}
		return tbl.Render(out)
	}
	cmd := withJSON(vpsCommand("snapshots", "List, take or delete database snapshots",
		"Snapshots of databases and caches, those of deleted ones included, each billed\nuntil deleted. Without a subcommand, lists them.",
		cobra.NoArgs, list))
	ls := withJSON(vpsCommand("list", "List the database snapshots", "List the database snapshots, newest first.", cobra.NoArgs, list))
	ls.Aliases = []string{"ls"}
	for _, c := range []*cobra.Command{cmd, ls} {
		c.Flags().StringVar(&database, "database", "", "Only those of this database (UUID or label)")
	}
	var label string
	var yes bool
	create := vpsCommand("create DATABASE", "Take a snapshot of a database or cache",
		"Take a snapshot of a running database the service reports available, billed\nuntil deleted. --label defaults to its label and the time.\n\nAsks first; --yes skips the prompt.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			db, err := s.database(args[0])
			if err != nil {
				return err
			}
			summary := fmt.Sprintf("About to snapshot %s %q, billed by the second on Usage Billing until you delete it.", engineName(db.Engine), db.Label)
			if err := confirmSpend(summary, "Take this snapshot?", yes, d.interactive, cmd.InOrStdin(), cmd.ErrOrStderr()); err != nil {
				return err
			}
			sn, err := s.client.CreateVPSDatabaseSnapshot(s.ctx, db.UUID, label)
			if err != nil {
				return maybeDone(err, "taken", "lyngbak vps databases snapshots")
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Snapshot %s is %s\n", sn.Label, sn.State)
			return nil
		})
	create.Flags().StringVar(&label, "label", "", "Display label")
	create.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	var delYes bool
	del := vpsCommand("delete SNAPSHOT", "Delete a database snapshot",
		"Delete a database snapshot, a final one too.\n\nAsks first; --yes skips the prompt (required without a terminal).",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			sn, err := s.databaseSnapshot(args[0])
			if err != nil {
				return err
			}
			if err := d.confirm(cmd, s, delYes, "delete", fmt.Sprintf("database snapshot %q of %s", sn.Label, dash(sn.SourceLabel)), "it cannot be restored from again"); err != nil {
				return err
			}
			if err := s.client.DeleteVPSDatabaseSnapshot(s.ctx, sn.UUID); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleting snapshot %s\n", sn.Label)
			return nil
		})
	del.Aliases = []string{"rm", "remove"}
	del.Flags().BoolVarP(&delYes, "yes", "y", false, "Skip the confirmation prompt")
	cmd.AddCommand(ls, create, del)
	return cmd
}

func databaseState(db api.VPSDatabase) string {
	if db.GatewayStatus == "" || db.GatewayStatus == db.State {
		return db.State
	}
	return db.State + " (" + db.GatewayStatus + ")"
}
