// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT

package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

const managedPolicyPrefix = "arn:aws:iam::aws:policy/"

// maxPolicyFile is far above the 6,144 characters a policy may hold; the API
// answers the exact limit.
const maxPolicyFile = 64 << 10

const iamAccess = "Takes the workspace's general settings and VPS manage together, as an owner or\n" +
	"admin signed in with Full access; a workspace token cannot."

func (d vpsDeps) newIAMCmd() *cobra.Command {
	cmd := vpsCommand("iam", "Manage access keys, roles and policies for programs using the VPS network",
		"What programs outside (Terraform, the aws CLI) and programs on a machine may do\n"+
			"through the VPS gateway's AWS-compatible API. Only in a region with IAM open.\n\n"+iamAccess,
		cobra.NoArgs, nil)
	cmd.AddCommand(d.newIAMKeysCmd(), d.newIAMRolesCmd(), d.newIAMPoliciesCmd())
	return cmd
}

// policyARN takes an ARN as it is, the name of one of the workspace's own
// policies, or the name of an AWS managed one such as ReadOnlyAccess.
func (s *vpsSession) policyARN(arg string) (string, error) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return "", exit.New(exit.CodeUsage, "policy is empty")
	}
	if strings.HasPrefix(arg, "arn:") {
		return arg, nil
	}
	ps, err := s.client.ListVPSPolicies(s.ctx)
	if err != nil {
		return "", err
	}
	for _, p := range ps {
		if strings.EqualFold(p.Name, arg) {
			return p.ARN, nil
		}
	}
	return managedPolicyPrefix + arg, nil
}

func policyLabel(arn string) string {
	if i := strings.LastIndex(arn, "/"); i >= 0 {
		return arn[i+1:]
	}
	return arn
}

func readPolicyFile(path string, in io.Reader) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", exit.New(exit.CodeUsage, "--file is required (\"-\" for stdin)")
	}
	src, label := in, "stdin"
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			return "", exit.Wrap(exit.CodeUsage, fmt.Errorf("read --file: %w", err))
		}
		defer f.Close()
		src, label = f, path
	}
	data, err := io.ReadAll(io.LimitReader(src, maxPolicyFile+1))
	if err != nil {
		return "", exit.Wrap(exit.CodeGeneral, fmt.Errorf("read %s: %w", label, err))
	}
	if len(data) > maxPolicyFile {
		return "", exit.New(exit.CodeUsage, label+" is larger than 64 KiB")
	}
	return string(data), nil
}

func (d vpsDeps) newIAMKeysCmd() *cobra.Command {
	list := func(cmd *cobra.Command, args []string) error {
		s, err := d.session(cmd)
		if err != nil {
			return err
		}
		ks, err := s.client.ListVPSAccessKeys(s.ctx)
		if err != nil {
			return err
		}
		if jsonOutput(cmd) {
			return printJSON(cmd, nonNil(ks))
		}
		out := cmd.OutOrStdout()
		if len(ks) == 0 {
			fmt.Fprintf(out, "No access keys in workspace %s; make one with: lyngbak vps iam keys create NAME --policy ReadOnlyAccess --reveal\n", s.workspace())
			return nil
		}
		tbl := output.NewTable([]string{"name", "access key", "on", "policy", "last used", "made by"})
		for _, k := range ks {
			tbl.Row(k.Name, k.AccessKeyID, onOff(k.Active), dash(k.Policy), formatTimestamp(k.LastUsedAt), dash(k.MadeBy))
		}
		return tbl.Render(out)
	}
	cmd := withJSON(vpsCommand("keys", "List, make, turn off or delete access keys",
		"Keys for programs outside the VPS network, each holding one policy. A workspace\n"+
			"has up to 10. Without a subcommand, lists them.\n\n"+iamAccess, cobra.NoArgs, list))
	ls := withJSON(vpsCommand("list", "List the access keys", "List the access keys.", cobra.NoArgs, list))
	ls.Aliases = []string{"ls"}
	cmd.AddCommand(ls, d.newIAMKeyCreateCmd(), d.newIAMKeySwitchCmd(true), d.newIAMKeySwitchCmd(false), d.newIAMKeyDeleteCmd())
	return cmd
}

func (s *vpsSession) accessKey(ident string) (api.VPSAccessKey, error) {
	ks, err := s.client.ListVPSAccessKeys(s.ctx)
	if err != nil {
		return api.VPSAccessKey{}, err
	}
	return pickOne(ks, ident, "access key", "lyngbak vps iam keys", s.workspace(),
		func(k api.VPSAccessKey) string { return k.AccessKeyID }, func(k api.VPSAccessKey) []string { return []string{k.Name} })
}

func (d vpsDeps) newIAMKeyCreateCmd() *cobra.Command {
	var policy string
	var reveal bool
	cmd := vpsCommand("create NAME", "Make an access key and print its secret once",
		"Make an access key holding one policy: the name of an AWS managed one (such as\n"+
			"ReadOnlyAccess, PowerUserAccess or AmazonEC2FullAccess), the name of one of\n"+
			"your own, or an ARN. The name cannot change later.\n\n"+
			"The secret is printed this once and kept nowhere, so --reveal is required. The\n"+
			"request is sent once and never repeated: if its answer is lost, delete the key\n"+
			"and make another.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			if !reveal {
				return exit.New(exit.CodeUsage, "the secret is shown only once; pass --reveal to print it")
			}
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			arn, err := s.policyARN(policy)
			if err != nil {
				return err
			}
			k, err := s.client.CreateVPSAccessKey(s.ctx, args[0], arn)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "Made access key %s holding %s\n", k.Name, policyLabel(k.PolicyARN))
			fmt.Fprintf(out, "AWS_ACCESS_KEY_ID=%s\nAWS_SECRET_ACCESS_KEY=%s\n", k.AccessKeyID, k.SecretAccessKey.Reveal())
			fmt.Fprintln(cmd.ErrOrStderr(), "Store the secret now; it is not shown again.")
			return nil
		})
	cmd.Flags().StringVar(&policy, "policy", "", "What the key may do: a policy name or ARN (required)")
	cmd.Flags().BoolVar(&reveal, "reveal", false, "Print the secret (required: it is shown only once)")
	_ = cmd.MarkFlagRequired("policy")
	return cmd
}

func (d vpsDeps) newIAMKeySwitchCmd(on bool) *cobra.Command {
	use, short, long := "off KEY", "Turn an access key off",
		"Refuse a key, by its access key ID or name, until it is turned on again.\n\nAsks first; --yes skips the prompt."
	if on {
		use, short, long = "on KEY", "Turn an access key on again", "Let a key that was turned off work again, by its access key ID or name."
	}
	var yes bool
	cmd := vpsCommand(use, short, long, cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		s, err := d.session(cmd)
		if err != nil {
			return err
		}
		k, err := s.accessKey(args[0])
		if err != nil {
			return err
		}
		if !on {
			if err := d.confirm(cmd, s, yes, "turn off", fmt.Sprintf("access key %s (%s)", k.Name, k.AccessKeyID), "programs using it are refused until it is on again"); err != nil {
				return err
			}
		}
		got, err := s.client.SetVPSAccessKey(s.ctx, k.AccessKeyID, on)
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Access key %s is %s\n", k.Name, onOff(got.Active))
		return nil
	})
	if !on {
		cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	}
	return cmd
}

func (d vpsDeps) newIAMKeyDeleteCmd() *cobra.Command {
	var yes bool
	cmd := vpsCommand("delete KEY", "Delete an access key",
		"Delete a key, by its access key ID or name. Programs using it stop at once.\n\nAsks first; --yes skips the prompt.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			k, err := s.accessKey(args[0])
			if err != nil {
				return err
			}
			if err := d.confirm(cmd, s, yes, "delete", fmt.Sprintf("access key %s (%s)", k.Name, k.AccessKeyID),
				"programs using it stop at once", "it cannot be brought back"); err != nil {
				return err
			}
			if err := s.client.DeleteVPSAccessKey(s.ctx, k.AccessKeyID); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted access key %s\n", k.Name)
			return nil
		})
	cmd.Aliases = []string{"rm"}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func (d vpsDeps) newIAMRolesCmd() *cobra.Command {
	list := func(cmd *cobra.Command, args []string) error {
		s, err := d.session(cmd)
		if err != nil {
			return err
		}
		rs, err := s.client.ListVPSRoles(s.ctx)
		if err != nil {
			return err
		}
		if jsonOutput(cmd) {
			return printJSON(cmd, nonNil(rs))
		}
		out := cmd.OutOrStdout()
		if len(rs) == 0 {
			fmt.Fprintf(out, "No roles in workspace %s; make one with: lyngbak vps iam roles create NAME --policy ReadOnlyAccess\n", s.workspace())
			return nil
		}
		tbl := output.NewTable([]string{"name", "policies", "machines"})
		for _, r := range rs {
			tbl.Row(r.Name, dash(policyNames(r)), dash(roleMachines(r)))
		}
		return tbl.Render(out)
	}
	cmd := withJSON(vpsCommand("roles", "List, make or delete roles for programs on machines",
		"A role gives a machine keys of its own through the instance metadata, replaced\n"+
			"every few hours. A workspace has up to 20 roles, a role up to 10 policies.\n"+
			"Without a subcommand, lists them.\n\n"+iamAccess, cobra.NoArgs, list))
	ls := withJSON(vpsCommand("list", "List the roles", "List the roles.", cobra.NoArgs, list))
	ls.Aliases = []string{"ls"}
	get := withJSON(vpsCommand("get NAME", "Show a role", "Show a role's policies and machines.", cobra.ExactArgs(1),
		func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			r, err := s.client.GetVPSRole(s.ctx, args[0])
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, r)
			}
			printRole(cmd.OutOrStdout(), *r)
			return nil
		}))
	cmd.AddCommand(ls, get, d.newIAMRoleCreateCmd(), d.newIAMRolePolicyCmd(true), d.newIAMRolePolicyCmd(false), d.newIAMRoleDeleteCmd())
	return cmd
}

func policyNames(r api.VPSRole) string {
	names := make([]string, 0, len(r.Policies))
	for _, p := range r.Policies {
		names = append(names, p.Name)
	}
	return strings.Join(names, ", ")
}

func roleMachines(r api.VPSRole) string {
	labels := make([]string, 0, len(r.Machines)+1)
	for _, m := range r.Machines {
		labels = append(labels, m.Label)
	}
	if r.MachinesElsewhere > 0 {
		labels = append(labels, fmt.Sprintf("%d in other projects", r.MachinesElsewhere))
	}
	return strings.Join(labels, ", ")
}

func printRole(w io.Writer, r api.VPSRole) {
	row := func(k, val string) { fmt.Fprintf(w, "%-12s %s\n", k+":", val) }
	row("Name", r.Name)
	row("ARN", r.ARN)
	row("Policies", dash(policyNames(r)))
	row("Machines", dash(roleMachines(r)))
	if !r.ForMachines {
		row("Note", "not for machines: made elsewhere without its instance profile")
	}
	row("Created", formatTimestamp(r.CreatedAt))
}

func (d vpsDeps) newIAMRoleCreateCmd() *cobra.Command {
	var policies []string
	var machine string
	cmd := vpsCommand("create NAME", "Make a role",
		"Make a role holding the given policies, each a policy name or ARN, and give it\n"+
			"to a running or stopped machine with --machine.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			req := api.CreateVPSRoleRequest{Name: args[0]}
			for _, p := range policies {
				arn, err := s.policyARN(p)
				if err != nil {
					return err
				}
				req.PolicyARNs = append(req.PolicyARNs, arn)
			}
			if machine != "" {
				m, err := s.machine(machine)
				if err != nil {
					return err
				}
				req.MachineUUID = m.UUID
			}
			r, err := s.client.CreateVPSRole(s.ctx, req)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Made role %s holding %s\n", r.Name, dash(policyNames(*r)))
			return nil
		})
	cmd.Flags().StringSliceVar(&policies, "policy", nil, "Policies it holds: names or ARNs, repeated or comma-separated (required)")
	cmd.Flags().StringVar(&machine, "machine", "", "A machine to give it to (UUID or label)")
	_ = cmd.MarkFlagRequired("policy")
	return cmd
}

func (d vpsDeps) newIAMRolePolicyCmd(add bool) *cobra.Command {
	use, short, long := "remove-policy ROLE POLICY", "Take a policy away from a role",
		"Take a policy away from a role; machines with it lose what it allowed within\nseconds.\n\nAsks first; --yes skips the prompt."
	if add {
		use, short, long = "add-policy ROLE POLICY", "Add a policy to a role", "Add a policy, by name or ARN, to a role; its machines may use it within seconds."
	}
	var yes bool
	cmd := vpsCommand(use, short, long, cobra.ExactArgs(2), func(cmd *cobra.Command, args []string) error {
		s, err := d.session(cmd)
		if err != nil {
			return err
		}
		arn, err := s.policyARN(args[1])
		if err != nil {
			return err
		}
		if !add {
			if err := d.confirm(cmd, s, yes, "take", fmt.Sprintf("policy %s away from role %s", policyLabel(arn), args[0]), "its machines lose what it allowed"); err != nil {
				return err
			}
		}
		r, err := s.client.ChangeVPSRolePolicy(s.ctx, args[0], arn, add)
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Role %s holds %s\n", r.Name, dash(policyNames(*r)))
		return nil
	})
	if !add {
		cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	}
	return cmd
}

func (d vpsDeps) newIAMRoleDeleteCmd() *cobra.Command {
	var yes bool
	cmd := vpsCommand("delete NAME", "Delete a role",
		"Delete a role. It is taken off its machines in every project, and the keys they\nhold stop working at once.\n\nAsks first; --yes skips the prompt.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			r, err := s.client.GetVPSRole(s.ctx, args[0])
			if err != nil {
				return err
			}
			items := []string{"it cannot be brought back"}
			if m := roleMachines(*r); m != "" {
				items = append([]string{"taken off " + m + "; their keys stop at once"}, items...)
			}
			if err := d.confirm(cmd, s, yes, "delete", "role "+r.Name, items...); err != nil {
				return err
			}
			if err := s.client.DeleteVPSRole(s.ctx, r.Name); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted role %s\n", r.Name)
			return nil
		})
	cmd.Aliases = []string{"rm"}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func (d vpsDeps) newIAMPoliciesCmd() *cobra.Command {
	list := func(cmd *cobra.Command, args []string) error {
		s, err := d.session(cmd)
		if err != nil {
			return err
		}
		ps, err := s.client.ListVPSPolicies(s.ctx)
		if err != nil {
			return err
		}
		if jsonOutput(cmd) {
			return printJSON(cmd, nonNil(ps))
		}
		out := cmd.OutOrStdout()
		if len(ps) == 0 {
			fmt.Fprintf(out, "No policies of your own in workspace %s; write one with: lyngbak vps iam policies create NAME --file policy.json\n", s.workspace())
			return nil
		}
		tbl := output.NewTable([]string{"name", "version", "used by", "updated"})
		for _, p := range ps {
			tbl.Row(p.Name, p.Version, dash(strings.Join(p.UsedBy, ", ")), formatTimestamp(p.UpdatedAt))
		}
		return tbl.Render(out)
	}
	cmd := withJSON(vpsCommand("policies", "List, write, change or delete your own policies",
		"Your own policies, in the policy JSON AWS uses, up to 6,144 characters and 20\n"+
			"policies. Saving a change makes a new version; the last 5 are kept. Without a\n"+
			"subcommand, lists them.\n\n"+iamAccess, cobra.NoArgs, list))
	ls := withJSON(vpsCommand("list", "List your own policies", "List your own policies.", cobra.NoArgs, list))
	ls.Aliases = []string{"ls"}
	get := withJSON(vpsCommand("get NAME", "Show a policy and its versions", "Show a policy's document in use and its versions.", cobra.ExactArgs(1),
		func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			p, err := s.client.GetVPSPolicy(s.ctx, args[0])
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, p)
			}
			printPolicy(cmd.OutOrStdout(), *p)
			return nil
		}))
	cmd.AddCommand(ls, get, d.newIAMPolicyWriteCmd(true), d.newIAMPolicyWriteCmd(false), d.newIAMPolicyUseCmd(),
		d.newIAMPolicyVersionDeleteCmd(), d.newIAMPolicyDeleteCmd())
	return cmd
}

func printPolicy(w io.Writer, p api.VPSPolicy) {
	row := func(k, val string) { fmt.Fprintf(w, "%-10s %s\n", k+":", val) }
	row("Name", p.Name)
	row("ARN", p.ARN)
	row("Used by", dash(strings.Join(p.UsedBy, ", ")))
	versions := make([]string, 0, len(p.Versions))
	for _, v := range p.Versions {
		if v.InUse {
			versions = append(versions, v.ID+" (in use)")
		} else {
			versions = append(versions, v.ID)
		}
	}
	row("Versions", dash(strings.Join(versions, ", ")))
	fmt.Fprintf(w, "\n%s\n", strings.TrimSpace(p.Document))
}

func (d vpsDeps) newIAMPolicyWriteCmd(create bool) *cobra.Command {
	use, short, long := "update NAME", "Save a new version of a policy",
		"Save the document as a new version of a policy and put it in use. When 5 are\nkept, the oldest not in use is deleted to make room."
	if create {
		use, short, long = "create NAME", "Write a policy", "Write a policy of your own from a JSON file, or \"-\" for stdin."
	}
	var file string
	cmd := vpsCommand(use, short, long, cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
		doc, err := readPolicyFile(file, cmd.InOrStdin())
		if err != nil {
			return err
		}
		s, err := d.session(cmd)
		if err != nil {
			return err
		}
		var p *api.VPSPolicy
		if create {
			p, err = s.client.CreateVPSPolicy(s.ctx, args[0], doc)
		} else {
			p, err = s.client.UpdateVPSPolicy(s.ctx, args[0], doc)
		}
		if err != nil {
			return err
		}
		fmt.Fprintf(cmd.OutOrStdout(), "Saved policy %s; %s is in use\n", p.Name, p.Version)
		return nil
	})
	cmd.Flags().StringVarP(&file, "file", "f", "", "The policy JSON (\"-\" for stdin) (required)")
	return cmd
}

func (d vpsDeps) newIAMPolicyUseCmd() *cobra.Command {
	return vpsCommand("use NAME VERSION", "Put an older version of a policy in use",
		"Put an older version of a policy, such as v2, in use again.", cobra.ExactArgs(2),
		func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			p, err := s.client.UseVPSPolicyVersion(s.ctx, args[0], args[1])
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Policy %s uses %s\n", p.Name, p.Version)
			return nil
		})
}

func (d vpsDeps) newIAMPolicyVersionDeleteCmd() *cobra.Command {
	var yes bool
	cmd := vpsCommand("delete-version NAME VERSION", "Delete a version of a policy",
		"Delete a version of a policy that is not in use.\n\nAsks first; --yes skips the prompt.", cobra.ExactArgs(2),
		func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			if err := d.confirm(cmd, s, yes, "delete", fmt.Sprintf("version %s of policy %s", args[1], args[0]), "it cannot be brought back"); err != nil {
				return err
			}
			if _, err := s.client.DeleteVPSPolicyVersion(s.ctx, args[0], args[1]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted version %s of policy %s\n", args[1], args[0])
			return nil
		})
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func (d vpsDeps) newIAMPolicyDeleteCmd() *cobra.Command {
	var yes bool
	cmd := vpsCommand("delete NAME", "Delete a policy",
		"Delete a policy and all its versions. Refused while a key or a role holds it.\n\nAsks first; --yes skips the prompt.",
		cobra.ExactArgs(1), func(cmd *cobra.Command, args []string) error {
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			if err := d.confirm(cmd, s, yes, "delete", "policy "+args[0], "it and all its versions are gone for good"); err != nil {
				return err
			}
			if err := s.client.DeleteVPSPolicy(s.ctx, args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted policy %s\n", args[0])
			return nil
		})
	cmd.Aliases = []string{"rm"}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func (d vpsDeps) newRoleCmd() *cobra.Command {
	var none, yes bool
	cmd := vpsCommand("role MACHINE [ROLE]", "Give a machine a role, or take it off",
		"Give a running or stopped machine a role, so programs on it get keys of their\n"+
			"own, or take it off with --none. Taken off, the key the machine has works for up\n"+
			"to 6 more hours; delete the role or take its policies away to stop it at once.\n\n"+
			iamAccess+"\n\nTaking it off asks first; --yes skips the prompt.",
		cobra.RangeArgs(1, 2), func(cmd *cobra.Command, args []string) error {
			if none == (len(args) == 2) {
				return exit.New(exit.CodeUsage, "name a role, or pass --none to take it off")
			}
			role := ""
			if !none {
				role = args[1]
			}
			s, err := d.session(cmd)
			if err != nil {
				return err
			}
			m, err := s.machine(args[0])
			if err != nil {
				return err
			}
			if none {
				if err := d.confirm(cmd, s, yes, "take", fmt.Sprintf("the role off machine %q", m.Label), "the key it holds works for up to 6 more hours"); err != nil {
					return err
				}
			}
			got, err := s.client.SetVPSMachineRole(s.ctx, m.UUID, role)
			if err != nil {
				return err
			}
			if got == nil {
				fmt.Fprintf(cmd.OutOrStdout(), "Machine %s has no role\n", m.Label)
			} else {
				fmt.Fprintf(cmd.OutOrStdout(), "Machine %s has the role %s\n", m.Label, *got)
			}
			return nil
		})
	cmd.Flags().BoolVar(&none, "none", false, "Take the machine's role off")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}
