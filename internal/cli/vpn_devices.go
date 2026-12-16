// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

const vpnDeviceWait = 15 * time.Minute

var vpnPoll = defaultPollConfig()

var vpnInterruptContext = func(ctx context.Context) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
}

func deviceTable(ds []api.VPNDevice) *output.Table {
	tbl := output.NewTable([]string{"name", "address", "status", "config"})
	for _, dv := range ds {
		cfg := "-"
		if dv.ConfigAvailable {
			cfg = "unread"
		}
		tbl.Row(dv.Name, dash(dv.AllocatedV4), dash(dv.Status), cfg)
	}
	return tbl
}

func findDevice(ds []api.VPNDevice, ident string, v api.VPC) (api.VPNDevice, error) {
	ident = strings.TrimSpace(ident)
	for _, dv := range ds {
		if strings.EqualFold(dv.UUID, ident) || dv.Name == ident {
			if dv.UUID == "" {
				return api.VPNDevice{}, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: device has no uuid")
			}
			return dv, nil
		}
	}
	return api.VPNDevice{}, exit.New(exit.CodeNotFound, fmt.Sprintf("VPC %s has no device %q; list them with: lyngbak vpcs vpn devices %s", v.Name, ident, vpcRef(v)))
}

func (d vpcsDeps) newVPNDevicesCmd() *cobra.Command {
	cmd := withJSON(&cobra.Command{
		Use:     "devices VPC",
		Aliases: []string{"device"},
		Short:   "Manage the WireGuard devices of a VPC",
		Long: "List, add and revoke the WireGuard devices that reach the VPC. Without a\n" +
			"subcommand, lists the devices of VPC.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.listDevices(cmd, args[0])
		},
	})
	list := withJSON(&cobra.Command{
		Use:           "list VPC",
		Aliases:       []string{"ls"},
		Short:         "List a VPC's WireGuard devices",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.listDevices(cmd, args[0])
		},
	})
	cmd.AddCommand(list, d.newDeviceAddCmd(), d.newDeviceRevokeCmd())
	return cmd
}

func (d vpcsDeps) listDevices(cmd *cobra.Command, ident string) error {
	t, err := d.target(cmd, ident)
	if err != nil {
		return err
	}
	ds, err := t.client.ListVPNDevices(t.ctx, t.vpc.UUID)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		return printJSON(cmd, ds)
	}
	out := cmd.OutOrStdout()
	if len(ds) == 0 {
		fmt.Fprintf(out, "VPC %s has no devices; add one with: lyngbak vpcs vpn devices add %s DEVICE --config-file DEVICE.conf\n", t.vpc.Name, vpcRef(t.vpc))
		return nil
	}
	return deviceTable(ds).Render(out)
}

func (d vpcsDeps) newDeviceAddCmd() *cobra.Command {
	var configFile string
	cmd := &cobra.Command{
		Use:     "add VPC DEVICE --config-file PATH",
		Aliases: []string{"create"},
		Short:   "Add a WireGuard device and save its configuration",
		Long: "Register a WireGuard device on the VPC's WireGuard gateway, wait until it is\n" +
			"active (up to 15 minutes), then save its configuration to PATH (mode 0600).\n" +
			"PATH must not exist yet.\n\n" +
			"The configuration holds the device's private key and can be downloaded only\n" +
			"once: if it is not saved, revoke the device and add it again. DEVICE is 2–30\n" +
			"lowercase letters, digits and hyphens.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.addDevice(cmd, args[0], strings.TrimSpace(args[1]), configFile)
		},
	}
	cmd.Flags().StringVar(&configFile, "config-file", "", "Write the WireGuard configuration to this new file (mode 0600)")
	return cmd
}

func (d vpcsDeps) addDevice(cmd *cobra.Command, vpc, name, configFile string) error {
	if err := checkNetworkName("device name", name); err != nil {
		return err
	}
	if strings.TrimSpace(configFile) == "" {
		return exit.New(exit.CodeUsage, "--config-file PATH is required; the configuration can be downloaded only once")
	}
	if err := checkNewSecretFile("--config-file", configFile, "configuration"); err != nil {
		return err
	}
	t, err := d.target(cmd, vpc)
	if err != nil {
		return err
	}
	ref := vpcRef(t.vpc)
	gateways, err := t.client.ListVPNGateways(t.ctx, t.vpc.UUID)
	if err != nil {
		return err
	}
	if _, ok := findGateway(gateways, api.GatewayWireGuard); !ok {
		return exit.New(exit.CodeUsage, fmt.Sprintf("VPC %s has no WireGuard gateway; enable it first: lyngbak vpcs vpn enable %s wireguard", t.vpc.Name, ref))
	}
	file, err := createSecretFile("--config-file", configFile)
	if err != nil {
		return err
	}
	defer file.discard()

	ctx, stop := vpnInterruptContext(t.ctx)
	defer stop()
	dev, err := t.client.CreateVPNDevice(ctx, t.vpc.UUID, name)
	if err != nil {
		return maybeDone(err, "added without its configuration reaching you (revoke it and add it again)", "lyngbak vpcs vpn devices "+ref)
	}
	if dev.UUID == "" {
		return exit.New(exit.CodeGeneral, fmt.Sprintf("lyngbak API returned an invalid response: device has no uuid; revoke it and add it again: lyngbak vpcs vpn devices revoke %s %s", ref, name))
	}
	afterAdd := func(err error) error {
		return exit.Wrap(exitCodeOf(err), fmt.Errorf("%w; device %s was added but its configuration was not saved; revoke it and add it again: lyngbak vpcs vpn devices revoke %s %s", err, name, ref, name))
	}
	errOut := cmd.ErrOrStderr()
	if dev.Status != "active" {
		fmt.Fprintf(errOut, "Added device %s; waiting for it to become active (up to %s)…\n", name, vpnDeviceWait)
		if dev, err = waitForDevice(ctx, t.client, t.vpc.UUID, *dev, errOut); err != nil {
			return afterAdd(err)
		}
	}
	cfg, err := t.client.GetVPNDeviceConfig(ctx, t.vpc.UUID, dev.UUID)
	if ctx.Err() != nil {
		return afterAdd(exit.New(exit.CodeCancelled, "stopped"))
	}
	if err != nil {
		if api.StatusCode(err) == http.StatusGone {
			err = exit.New(exit.CodeGeneral, "the configuration is no longer available (already read, or its 15-minute window expired)")
		}
		return afterAdd(err)
	}
	if strings.TrimSpace(cfg.Config.Reveal()) == "" {
		return afterAdd(exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: empty configuration"))
	}
	if err := file.write(cfg.Config.Reveal()); err != nil {
		return afterAdd(err)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Device %s is active at %s; WireGuard configuration written to %s (mode 0600).\n", name, dash(dev.AllocatedV4), configFile)
	fmt.Fprintln(errOut, "It cannot be downloaded again; keep the file safe; it holds the device's private key.")
	return nil
}

func waitForDevice(ctx context.Context, client *api.Client, vpc string, dev api.VPNDevice, errOut io.Writer) (*api.VPNDevice, error) {
	poll := vpnPoll
	ctx, cancel := context.WithTimeout(ctx, vpnDeviceWait)
	defer cancel()
	deadline := poll.now().Add(vpnDeviceWait)
	last := dev.Status
	stopped := func() error {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return exit.New(exit.CodeNetwork, fmt.Sprintf("timed out after %s waiting for device %s to become active (last status: %s)", vpnDeviceWait, dev.Name, dash(last)))
		}
		return exit.New(exit.CodeCancelled, "stopped waiting")
	}
	for {
		cur, err := client.GetVPNDevice(ctx, vpc, dev.UUID)
		if ctx.Err() != nil {
			return nil, stopped()
		}
		switch {
		case err != nil && !isTransportError(err):
			return nil, err
		case err == nil:
			if cur.Status != last {
				fmt.Fprintf(errOut, "  status: %s\n", dash(cur.Status))
				last = cur.Status
			}
			switch cur.Status {
			case "active":
				return cur, nil
			case "failed":
				return nil, exit.New(exit.CodeGeneral, fmt.Sprintf("device %s failed to register", dev.Name))
			}
		}
		if !poll.now().Before(deadline) {
			return nil, exit.New(exit.CodeNetwork, fmt.Sprintf("timed out after %s waiting for device %s to become active (last status: %s)", vpnDeviceWait, dev.Name, dash(last)))
		}
		if err := poll.sleep(ctx, poll.interval); err != nil {
			return nil, stopped()
		}
	}
}

func (d vpcsDeps) newDeviceRevokeCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:     "revoke VPC DEVICE",
		Aliases: []string{"delete", "rm", "remove"},
		Short:   "Revoke a WireGuard device",
		Long: "Remove the device from the WireGuard gateway; it stops reaching the VPC\n" +
			"once the change is applied. DEVICE is its name or UUID.\n\n" +
			"Asks first; --yes skips the prompt (required without a terminal).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			t, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			ds, err := t.client.ListVPNDevices(t.ctx, t.vpc.UUID)
			if err != nil {
				return err
			}
			dv, err := findDevice(ds, args[1], t.vpc)
			if err != nil {
				return err
			}
			if err := confirmDestructive(cmd, t.client, d.interactive, yes, destructive{
				verb: "revoke", what: fmt.Sprintf("device %q", dv.Name), target: vpcLabel(t.vpc),
				items: []string{"address " + dash(dv.AllocatedV4) + ", status " + dash(dv.Status), "it can no longer reach the VPC; its configuration stops working"},
			}); err != nil {
				return err
			}
			if err := t.client.DeleteVPNDevice(t.ctx, t.vpc.UUID, dv.UUID); err != nil {
				return maybeDone(err, "revoked", "lyngbak vpcs vpn devices "+vpcRef(t.vpc))
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Revoking device %s on VPC %s.\n", dv.Name, t.vpc.Name)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Revoke without asking")
	return cmd
}
