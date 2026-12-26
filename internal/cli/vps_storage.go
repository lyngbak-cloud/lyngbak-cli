// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

func (s *vpsSession) volume(ident string) (api.VPSVolume, error) {
	vs, err := s.client.ListVPSVolumes(s.ctx)
	if err != nil {
		return api.VPSVolume{}, err
	}
	return pickOne(vs, ident, "volume", "lyngbak vps volumes", s.workspace(),
		func(v api.VPSVolume) string { return v.UUID }, func(v api.VPSVolume) []string { return []string{v.Label} })
}

func (s *vpsSession) snapshot(ident string) (api.VPSSnapshot, error) {
	ss, err := s.client.ListVPSSnapshots(s.ctx, "", "")
	if err != nil {
		return api.VPSSnapshot{}, err
	}
	return pickOne(ss, ident, "snapshot", "lyngbak vps snapshots", s.workspace(),
		func(v api.VPSSnapshot) string { return v.UUID }, func(v api.VPSSnapshot) []string { return []string{v.Label} })
}

// machineLabels maps machine UUIDs to labels, for the lists that name them.
func (s *vpsSession) machineLabels() map[string]string {
	vs, err := s.client.ListVPS(s.ctx, "")
	if err != nil {
		return nil
	}
	m := make(map[string]string, len(vs))
	for _, v := range vs {
		m[v.UUID] = v.Label
	}
	return m
}

func labelOf(labels map[string]string, uuid string) string {
	if uuid == "" {
		return "-"
	}
	if l := labels[uuid]; l != "" {
		return l
	}
	return uuid
}

func (d vpsDeps) newVolumesCmd() *cobra.Command {
	cmd := withJSON(vpsCommand("volumes", "Manage VPS volumes",
		"Extra disks for machines, billed by the GB until deleted, on a machine or\nnot. Without a subcommand, lists them.",
		cobra.NoArgs, func(cmd *cobra.Command, args []string) error { return d.listVolumes(cmd) }))
	cmd.Aliases = []string{"volume"}
	list := withJSON(vpsCommand("list", "List the volumes", "List the workspace's volumes, newest first.", cobra.NoArgs,
		func(cmd *cobra.Command, args []string) error { return d.listVolumes(cmd) }))
	list.Aliases = []string{"ls"}
	cmd.AddCommand(list, d.newVolumeGetCmd(), d.newVolumeCreateCmd(), d.newVolumeDeleteCmd(),
		d.newVolumeAttachCmd(), d.newVolumeDetachCmd(), d.newVolumeGrowCmd())
	return cmd
}

func (d vpsDeps) listVolumes(cmd *cobra.Command) error {
	s, err := d.session(cmd)
	if err != nil {
		return err
	}
	vs, err := s.client.ListVPSVolumes(s.ctx)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, nonNil(vs))
	}
	out := cmd.OutOrStdout()
	if len(vs) == 0 {
		fmt.Fprintf(out, "No volumes in workspace %s; make one with: lyngbak vps volumes create LABEL --size GB --machine MACHINE\n", s.workspace())
		return nil
	}
	labels := s.machineLabels()
	tbl := output.NewTable([]string{"label", "state", "size", "region", "machine", "device"})
	for _, v := range vs {
		tbl.Row(v.Label, v.State, fmt.Sprintf("%d GB", v.SizeGB), dash(v.RegionCode), labelOf(labels, v.InstanceID), dash(v.DevicePath))
	}
	return tbl.Render(out)
}

func (d vpsDeps) newVolumeGetCmd() *cobra.Command {
	return withJSON(vpsCommand("get VOLUME", "Show a volume", "Show a volume's size, region and the machine it is on.", cobra.ExactArgs(1),
		func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			v, err := s.volume(args[0])
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, v)
			}
			w := cmd.OutOrStdout()
			row := func(k, val string) { fmt.Fprintf(w, "%-10s %s\n", k+":", val) }
			row("Label", v.Label)
			row("UUID", v.UUID)
			row("State", v.State)
			row("Size", fmt.Sprintf("%d GB", v.SizeGB))
			row("Region", dash(v.RegionCode))
			row("Machine", labelOf(s.machineLabels(), v.InstanceID))
			row("Device", dash(v.DevicePath))
			if v.MonthCents != nil {
				row("Month", formatCents(*v.MonthCents))
			}
			if v.FailureMessage != "" {
				row("Failed", v.FailureMessage)
			}
			row("Created", formatTimestamp(v.CreatedAt))
			return nil
		}))
}

func (d vpsDeps) newVolumeCreateCmd() *cobra.Command {
	var sizeGB int
	var region, machine, snapshot string
	var yes bool
	cmd := vpsCommand("create LABEL", "Make a volume",
		"Make a volume of --size GB (1 to 16384), attached to --machine, or in\n"+
			"--region. --snapshot fills it from a snapshot of the region, at the\n"+
			"snapshot's size when --size is left out. Billed by the GB on Usage Billing\n"+
			"until deleted.\n\nAsks first; --yes skips the prompt.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			if machine == "" && region == "" {
				return exit.New(exit.CodeUsage, "pass --machine to attach it, or --region")
			}
			if sizeGB == 0 && snapshot == "" {
				return exit.New(exit.CodeUsage, "pass --size GB, or --snapshot")
			}
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			req := api.CreateVPSVolumeRequest{Label: args[0], SizeGB: sizeGB, RegionCode: region}
			where := "in " + region
			if machine != "" {
				m, err := s.machine(machine)
				if err != nil {
					return err
				}
				req.InstanceID, req.RegionCode, where = m.UUID, "", fmt.Sprintf("on machine %q", m.Label)
			}
			if snapshot != "" {
				snap, err := s.snapshot(snapshot)
				if err != nil {
					return err
				}
				req.SnapshotID = snap.UUID
			}
			size := "the snapshot's size"
			if sizeGB > 0 {
				size = fmt.Sprintf("%d GB", sizeGB)
			}
			summary := fmt.Sprintf("About to make volume %q of %s %s, billed by the GB on Usage Billing until you delete it.", req.Label, size, where)
			if err := confirmSpend(summary, "Make this volume?", yes, d.interactive, cmd.InOrStdin(), cmd.ErrOrStderr()); err != nil {
				return err
			}
			v, err := s.client.CreateVPSVolume(s.ctx, req)
			if err != nil {
				return maybeDone(err, "made", "lyngbak vps volumes")
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Volume %s is %s\n", v.Label, v.State)
			return nil
		})
	f := cmd.Flags()
	f.IntVar(&sizeGB, "size", 0, "Size in GB, 1 to 16384")
	f.StringVar(&region, "region", "", "Region code, when --machine is not given")
	f.StringVar(&machine, "machine", "", "Machine to attach it to (UUID or label)")
	f.StringVar(&snapshot, "snapshot", "", "Snapshot to fill it from (UUID or label)")
	f.BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func (d vpsDeps) volumeAct(cmd *cobra.Command, ident string, ask func(*vpsSession, api.VPSVolume) error, act func(*vpsSession, api.VPSVolume) (*api.VPSVolume, error), done string) error {
	s, err := d.session(cmd)
	if err != nil {
		return err
	}
	v, err := s.volume(ident)
	if err != nil {
		return err
	}
	if ask != nil {
		if err := ask(s, v); err != nil {
			return err
		}
	}
	got, err := act(s, v)
	if err != nil {
		return err
	}
	if got == nil || got.UUID == "" {
		fmt.Fprintf(cmd.OutOrStdout(), "%s volume %s\n", done, v.Label)
		return nil
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s volume %s; it is %s\n", done, got.Label, got.State)
	return nil
}

func (d vpsDeps) newVolumeDeleteCmd() *cobra.Command {
	var yes bool
	cmd := vpsCommand("delete VOLUME", "Delete a detached volume",
		"Delete a detached volume and what it holds.\n\nAsks first; --yes skips the prompt (required without a terminal).",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			return d.volumeAct(cmd, args[0], func(s *vpsSession, v api.VPSVolume) error {
				return d.confirm(cmd, s, yes, "delete", fmt.Sprintf("volume %q (%d GB)", v.Label, v.SizeGB), "what it holds is deleted for good")
			}, func(s *vpsSession, v api.VPSVolume) (*api.VPSVolume, error) {
				return nil, s.client.DeleteVPSVolume(s.ctx, v.UUID)
			}, "Deleting")
		})
	cmd.Aliases = []string{"rm", "remove"}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func (d vpsDeps) newVolumeAttachCmd() *cobra.Command {
	return vpsCommand("attach VOLUME MACHINE", "Attach a volume to a machine",
		"Attach an available volume to a running or stopped machine of its region.", cobra.ExactArgs(2),
		func(cmd *cobra.Command, args []string) error {
			return d.volumeAct(cmd, args[0], nil, func(s *vpsSession, v api.VPSVolume) (*api.VPSVolume, error) {
				m, err := s.machine(args[1])
				if err != nil {
					return nil, err
				}
				return s.client.AttachVPSVolume(s.ctx, v.UUID, m.UUID)
			}, "Attaching")
		})
}

func (d vpsDeps) newVolumeDetachCmd() *cobra.Command {
	var yes bool
	cmd := vpsCommand("detach VOLUME", "Detach a volume from its machine",
		"Detach a volume; it stays billed until deleted. Unmount it on the machine\nfirst.\n\nAsks first; --yes skips the prompt.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			return d.volumeAct(cmd, args[0], func(s *vpsSession, v api.VPSVolume) error {
				return d.confirm(cmd, s, yes, "detach", fmt.Sprintf("volume %q from its machine", v.Label), "what runs on the machine loses the disk")
			}, func(s *vpsSession, v api.VPSVolume) (*api.VPSVolume, error) {
				return s.client.DetachVPSVolume(s.ctx, v.UUID)
			}, "Detaching")
		})
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func (d vpsDeps) newVolumeGrowCmd() *cobra.Command {
	var sizeGB int
	var yes bool
	cmd := vpsCommand("grow VOLUME", "Make a volume larger",
		"Grow a volume to --size GB; a volume never shrinks.\n\nAsks first; --yes skips the prompt.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			return d.volumeAct(cmd, args[0], func(s *vpsSession, v api.VPSVolume) error {
				summary := fmt.Sprintf("About to grow volume %q from %d GB to %d GB, billed by the GB on Usage Billing; it cannot shrink again.", v.Label, v.SizeGB, sizeGB)
				return confirmSpend(summary, "Grow it?", yes, d.interactive, cmd.InOrStdin(), cmd.ErrOrStderr())
			}, func(s *vpsSession, v api.VPSVolume) (*api.VPSVolume, error) {
				return s.client.GrowVPSVolume(s.ctx, v.UUID, sizeGB)
			}, "Growing")
		})
	cmd.Flags().IntVar(&sizeGB, "size", 0, "New size in GB (required)")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	_ = cmd.MarkFlagRequired("size")
	return cmd
}

func (d vpsDeps) newSnapshotsCmd() *cobra.Command {
	var kind, machine string
	list := func(cmd *cobra.Command, args []string) error { return d.listSnapshots(cmd, kind, machine) }
	cmd := withJSON(vpsCommand("snapshots", "Manage snapshots of machines and volumes",
		"Copies of a machine's disk or a volume. Manual ones are billed by the GB until\n"+
			"deleted, also after their machine is gone; daily backups go with their\n"+
			"machine. Without a subcommand, lists them.",
		cobra.NoArgs, list))
	cmd.Aliases = []string{"snapshot"}
	ls := withJSON(vpsCommand("list", "List the snapshots", "List the snapshots, newest first.", cobra.NoArgs, list))
	ls.Aliases = []string{"ls"}
	for _, c := range []*cobra.Command{cmd, ls} {
		c.Flags().StringVar(&kind, "kind", "", "manual or backup")
		c.Flags().StringVar(&machine, "machine", "", "Only the snapshots of this machine (UUID or label)")
	}
	cmd.AddCommand(ls, d.newSnapshotGetCmd(), d.newSnapshotCreateCmd(), d.newSnapshotDeleteCmd())
	return cmd
}

func (d vpsDeps) listSnapshots(cmd *cobra.Command, kind, machine string) error {
	s, err := d.session(cmd)
	if err != nil {
		return err
	}
	machineID := ""
	if machine != "" {
		m, err := s.machine(machine)
		if err != nil {
			return err
		}
		machineID = m.UUID
	}
	ss, err := s.client.ListVPSSnapshots(s.ctx, kind, machineID)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, nonNil(ss))
	}
	out := cmd.OutOrStdout()
	if len(ss) == 0 {
		fmt.Fprintf(out, "No snapshots in workspace %s; take one with: lyngbak vps snapshots create LABEL --machine MACHINE\n", s.workspace())
		return nil
	}
	tbl := output.NewTable([]string{"label", "kind", "state", "size", "region", "of", "created"})
	for _, sn := range ss {
		tbl.Row(sn.Label, sn.Kind, sn.State, fmt.Sprintf("%d GB", sn.SizeGB), dash(sn.RegionCode), dash(sn.SourceLabel), formatTimestamp(sn.CreatedAt))
	}
	return tbl.Render(out)
}

func (d vpsDeps) newSnapshotGetCmd() *cobra.Command {
	return withJSON(vpsCommand("get SNAPSHOT", "Show a snapshot", "Show a snapshot's kind, size and what it copies.", cobra.ExactArgs(1),
		func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			sn, err := s.snapshot(args[0])
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, sn)
			}
			printSnapshot(cmd.OutOrStdout(), sn)
			return nil
		}))
}

func printSnapshot(w io.Writer, sn api.VPSSnapshot) {
	row := func(k, val string) { fmt.Fprintf(w, "%-10s %s\n", k+":", val) }
	row("Label", sn.Label)
	row("UUID", sn.UUID)
	row("Kind", sn.Kind)
	row("State", sn.State)
	row("Size", fmt.Sprintf("%d GB", sn.SizeGB))
	row("Region", dash(sn.RegionCode))
	row("Of", dash(sn.SourceLabel))
	row("System", dash(sn.System))
	if sn.MonthCents != nil {
		row("Month", formatCents(*sn.MonthCents))
	}
	if sn.FailureMessage != "" {
		row("Failed", sn.FailureMessage)
	}
	row("Created", formatTimestamp(sn.CreatedAt))
}

func (d vpsDeps) newSnapshotCreateCmd() *cobra.Command {
	var machine, volume string
	var yes bool
	cmd := vpsCommand("create LABEL", "Take a snapshot of a machine's disk or a volume",
		"Take a snapshot of --machine's disk or of --volume, which must be on a\n"+
			"machine. It is ready in a few minutes and billed by the GB of the disk it\n"+
			"copies until deleted. Not on the Value line.\n\nAsks first; --yes skips the prompt.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			if (machine == "") == (volume == "") {
				return exit.New(exit.CodeUsage, "pass one of --machine or --volume")
			}
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			req := api.CreateVPSSnapshotRequest{Label: args[0]}
			var of string
			if machine != "" {
				m, err := s.machine(machine)
				if err != nil {
					return err
				}
				req.InstanceID, of = m.UUID, fmt.Sprintf("the disk of machine %q (%d GB)", m.Label, m.DiskGB)
			} else {
				v, err := s.volume(volume)
				if err != nil {
					return err
				}
				req.VolumeID, of = v.UUID, fmt.Sprintf("volume %q (%d GB)", v.Label, v.SizeGB)
			}
			summary := fmt.Sprintf("About to snapshot %s, billed by the GB on Usage Billing until you delete it.", of)
			if err := confirmSpend(summary, "Take this snapshot?", yes, d.interactive, cmd.InOrStdin(), cmd.ErrOrStderr()); err != nil {
				return err
			}
			sn, err := s.client.CreateVPSSnapshot(s.ctx, req)
			if err != nil {
				return maybeDone(err, "taken", "lyngbak vps snapshots")
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Snapshot %s is %s\n", sn.Label, sn.State)
			return nil
		})
	cmd.Flags().StringVar(&machine, "machine", "", "Machine whose disk to copy (UUID or label)")
	cmd.Flags().StringVar(&volume, "volume", "", "Volume to copy (UUID or label)")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func (d vpsDeps) newSnapshotDeleteCmd() *cobra.Command {
	var yes bool
	cmd := vpsCommand("delete SNAPSHOT", "Delete a manual snapshot",
		"Delete a manual snapshot. A backup goes with its machine, or when backups are\nturned off.\n\nAsks first; --yes skips the prompt (required without a terminal).",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			sn, err := s.snapshot(args[0])
			if err != nil {
				return err
			}
			if err := d.confirm(cmd, s, yes, "delete", fmt.Sprintf("snapshot %q of %s", sn.Label, dash(sn.SourceLabel))); err != nil {
				return err
			}
			if err := s.client.DeleteVPSSnapshot(s.ctx, sn.UUID); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleting snapshot %s\n", sn.Label)
			return nil
		})
	cmd.Aliases = []string{"rm", "remove"}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func (d vpsDeps) newAddressesCmd() *cobra.Command {
	list := func(cmd *cobra.Command, args []string) error {
		s, err := d.session(cmd)
		if err != nil {
			return err
		}
		as, err := s.client.ListVPSAddresses(s.ctx)
		if err != nil {
			return err
		}
		if jsonOutput(cmd) {
			return printJSON(cmd, nonNil(as))
		}
		out := cmd.OutOrStdout()
		if len(as) == 0 {
			fmt.Fprintf(out, "No reserved IPv4 addresses in workspace %s; reserve one with: lyngbak vps ipv4 MACHINE reserved\n", s.workspace())
			return nil
		}
		labels := s.machineLabels()
		tbl := output.NewTable([]string{"address", "region", "machine", "month"})
		for _, a := range as {
			price := "-"
			if a.MonthCents != nil {
				price = formatCents(*a.MonthCents)
			}
			tbl.Row(a.PublicIP, dash(a.RegionCode), labelOf(labels, a.InstanceID), price)
		}
		return tbl.Render(out)
	}
	cmd := withJSON(vpsCommand("addresses", "List or release reserved IPv4 addresses",
		"The reserved IPv4 addresses the workspace holds, each billed until released.\nWithout a subcommand, lists them.",
		cobra.NoArgs, list))
	ls := withJSON(vpsCommand("list", "List the reserved addresses", "List the reserved IPv4 addresses, newest first.", cobra.NoArgs, list))
	ls.Aliases = []string{"ls"}
	var yes bool
	release := vpsCommand("release ADDRESS", "Release a reserved IPv4",
		"Give a reserved address back, by its IP or UUID, and stop its billing.\nRefused while it is on a live machine.\n\nAsks first; --yes skips the prompt.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			as, err := s.client.ListVPSAddresses(s.ctx)
			if err != nil {
				return err
			}
			a, err := pickOne(as, args[0], "address", "lyngbak vps addresses", s.workspace(),
				func(a api.VPSAddress) string { return a.UUID }, func(a api.VPSAddress) []string { return []string{a.PublicIP} })
			if err != nil {
				return err
			}
			if err := d.confirm(cmd, s, yes, "release", "reserved IPv4 "+a.PublicIP, "it cannot be had back"); err != nil {
				return err
			}
			if err := s.client.ReleaseVPSAddress(s.ctx, a.UUID); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Released %s\n", a.PublicIP)
			return nil
		})
	release.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	cmd.AddCommand(ls, release)
	return cmd
}
