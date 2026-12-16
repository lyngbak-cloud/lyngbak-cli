// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/lyngbak-cloud/lyngbak-cli/internal/api"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/envvar"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/exit"
	"github.com/lyngbak-cloud/lyngbak-cli/internal/output"
)

// maxBucketDocSize bounds a policy or ACL file read into memory.
const maxBucketDocSize = 1 << 20

type bucketsDeps struct {
	newClient   clientFactory
	newTransfer func() *api.Transfer
	interactive func(io.Reader) bool
	workspace   *string
}

func newBucketsCmd() *cobra.Command {
	return newBucketsCmdWith(func(t string) *api.Client { return api.NewClient(t) }, api.NewTransfer, isTTY)
}

func newBucketsCmdWith(newClient clientFactory, newTransfer func() *api.Transfer, interactive func(io.Reader) bool) *cobra.Command {
	var workspace string
	d := bucketsDeps{newClient: newClient, newTransfer: newTransfer, interactive: interactive, workspace: &workspace}
	cmd := withJSON(&cobra.Command{
		Use:     "buckets",
		Aliases: []string{"bucket"},
		Short:   "Manage S3-compatible buckets and their objects",
		Long: "Create, inspect, resize and delete the workspace's S3-compatible buckets, set\n" +
			"their visibility, policy and ACL, and list, copy, rename and delete their\n" +
			"objects. Without a subcommand, lists the buckets.\n\n" +
			"Buckets are addressed by name, UUID or (when unique) label; objects as\n" +
			"BUCKET/KEY.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.list(cmd)
		},
	})
	cmd.PersistentFlags().StringVarP(&workspace, "workspace", "w", "", "Workspace UUID for this command (overrides $LYNGBAK_WORKSPACE and the pinned one)")
	cmd.AddCommand(d.newListCmd(), d.newGetCmd(), d.newCreateCmd(), d.newUpdateCmd(), d.newDeleteCmd(),
		d.newPolicyCmd(), d.newACLCmd())
	d.addObjectCmds(cmd)
	return cmd
}

func (d bucketsDeps) session(cmd *cobra.Command) (context.Context, *api.Client, error) {
	ctx, client, _, err := openSession(cmd, d.newClient, appSelector{workspace: *d.workspace})
	return ctx, client, err
}

// target binds the workspace and finds the bucket named by ident in the
// list (which carries no credentials).
func (d bucketsDeps) target(cmd *cobra.Command, ident string) (context.Context, *api.Client, api.Bucket, error) {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return nil, nil, api.Bucket{}, err
	}
	bs, err := client.ListBuckets(ctx)
	if err != nil {
		return nil, nil, api.Bucket{}, err
	}
	b, err := findBucket(bs, ident, boundWorkspaceLabel(client))
	if err != nil {
		return nil, nil, api.Bucket{}, err
	}
	return ctx, client, b, nil
}

// findBucket matches a UUID, then a name, then a label that only one
// bucket has.
func findBucket(bs []api.Bucket, ident, workspace string) (api.Bucket, error) {
	ident = strings.TrimSpace(ident)
	valid := func(b api.Bucket) (api.Bucket, error) {
		// An empty UUID would address the /buckets collection.
		if b.UUID == "" {
			return api.Bucket{}, exit.New(exit.CodeGeneral, "lyngbak API returned an invalid response: bucket has no uuid")
		}
		return b, nil
	}
	for _, b := range bs {
		if strings.EqualFold(b.UUID, ident) || b.Name == ident {
			return valid(b)
		}
	}
	var hits []api.Bucket
	for _, b := range bs {
		if b.Label == ident {
			hits = append(hits, b)
		}
	}
	switch len(hits) {
	case 1:
		return valid(hits[0])
	case 0:
		return api.Bucket{}, exit.New(exit.CodeNotFound, fmt.Sprintf("bucket %q not found in workspace %s; list them with: lyngbak buckets", ident, workspace))
	}
	names := make([]string, len(hits))
	for i, h := range hits {
		names[i] = h.Name
	}
	return api.Bucket{}, exit.New(exit.CodeUsage, fmt.Sprintf("%d buckets are labelled %q; use a name: %s", len(hits), ident, strings.Join(names, ", ")))
}

func (d bucketsDeps) newListCmd() *cobra.Command {
	var limit int
	var all bool
	cmd := withJSON(&cobra.Command{
		Use:     "list [BUCKET[/PREFIX]]",
		Aliases: []string{"ls"},
		Short:   "List the buckets, or the objects in one",
		Long: "Without an argument, list the workspace's buckets with their visibility,\n" +
			"usage, placement and project.\n\n" +
			"With BUCKET[/PREFIX], list one folder level of objects under PREFIX, like\n" +
			"`aws s3 ls`: folders end in \"/\". One page of --limit objects (default 100)\n" +
			"is shown; --all follows the pages to the end.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				return d.listObjects(cmd, args[0], limit, all)
			}
			if cmd.Flags().Changed("limit") || all {
				return exit.New(exit.CodeUsage, "--limit and --all list objects; name a bucket: lyngbak buckets ls BUCKET[/PREFIX]")
			}
			return d.list(cmd)
		},
	})
	cmd.Flags().IntVar(&limit, "limit", 100, "Objects per page")
	cmd.Flags().BoolVar(&all, "all", false, "List every page of objects")
	return cmd
}

func (d bucketsDeps) list(cmd *cobra.Command) error {
	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	bs, err := client.ListBuckets(ctx)
	if err != nil {
		return err
	}
	if jsonOutput(cmd) {
		for i := range bs {
			bs[i] = bucketForJSON(bs[i], false)
		}
		return printJSON(cmd, bs)
	}
	out := cmd.OutOrStdout()
	if len(bs) == 0 {
		fmt.Fprintf(out, "No buckets in workspace %s; create one with: lyngbak buckets create --label LABEL (--compute NAME | --usage --region REGION | --pool)\n", boundWorkspaceLabel(client))
		return nil
	}
	projects := projectNames(ctx, client)
	var computes map[string]string
	for _, b := range bs {
		if b.ResourceID != "" {
			computes = computeNames(ctx, client)
			break
		}
	}
	tbl := output.NewTable([]string{"name", "visibility", "size", "placement", "project"})
	for _, b := range bs {
		if name := computes[strings.ToLower(b.ResourceID)]; b.Compute == nil && name != "" {
			b.Compute = &api.Resource{UUID: b.ResourceID, Name: name}
		}
		tbl.Row(b.Name, visibilityLabel(b.Visibility), bucketSize(b), bucketPlacement(b), bucketProject(projects, b.ProjectID))
	}
	return tbl.Render(out)
}

func visibilityLabel(v string) string {
	switch v {
	case api.BucketPublic:
		return "public"
	case api.BucketPrivate:
		return "private"
	}
	return dash(v)
}

// bucketSize is the data held against the disk size.
func bucketSize(b api.Bucket) string {
	if b.QuotaBytes <= 0 {
		return bucketUsage(b)
	}
	return bucketUsage(b) + "/" + humanBytes(b.QuotaBytes)
}

func bucketUsage(b api.Bucket) string {
	if b.UsageBytes < 0 {
		return "unknown"
	}
	return humanBytes(b.UsageBytes)
}

func bucketObjectCount(b api.Bucket) string {
	if b.ObjectCount < 0 {
		return "unknown objects"
	}
	return count(int(b.ObjectCount), "object", "objects")
}

// bucketPlacement names where a bucket's disk comes from, in placement's
// words: the compute, "usage" or "pool".
func bucketPlacement(b api.Bucket) string {
	switch b.Billing {
	case "pay_per_use":
		return "usage"
	case "workspace_pool":
		return "pool"
	}
	if b.Compute != nil && b.Compute.Name != "" {
		return b.Compute.Name
	}
	if b.ResourceID != "" {
		return b.ResourceID
	}
	return dash(b.Billing)
}

func bucketProject(projects map[string]string, id string) string {
	if id == "" {
		return "-"
	}
	if name := projects[strings.ToLower(id)]; name != "" {
		return name
	}
	return id
}

func (d bucketsDeps) newGetCmd() *cobra.Command {
	var reveal bool
	cmd := withJSON(&cobra.Command{
		Use:   "get BUCKET",
		Short: "Show a bucket's details and S3 credentials",
		Long: "Show a bucket's state, visibility, placement, usage, S3 endpoint and\n" +
			"credentials. The access key and secret key are masked unless --reveal is\n" +
			"given. Point any S3 client at the endpoint with path-style addressing.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, client, b, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			full, err := client.GetBucket(ctx, b.UUID)
			if err != nil {
				return err
			}
			if jsonOutput(cmd) {
				return printJSON(cmd, bucketForJSON(*full, reveal))
			}
			printBucket(cmd.OutOrStdout(), *full, projectNames(ctx, client), reveal)
			return nil
		},
	})
	cmd.Flags().BoolVar(&reveal, "reveal", false, "Show the access key and secret key")
	return cmd
}

func printBucket(w io.Writer, b api.Bucket, projects map[string]string, reveal bool) {
	row := func(k, v string) { fmt.Fprintf(w, "%-12s %s\n", k+":", v) }
	row("Name", b.Name)
	row("Label", dash(b.Label))
	row("UUID", b.UUID)
	row("State", dash(b.State))
	row("Visibility", visibilityLabel(b.Visibility))
	row("Placement", bucketPlacement(b))
	row("Region", dash(b.RegionCode))
	row("Project", bucketProject(projects, b.ProjectID))
	row("Size", fmt.Sprintf("%s (%s)", bucketSize(b), bucketObjectCount(b)))
	row("Policy", setOrNone(b.Policy))
	row("ACL", setOrNone(b.ACL))
	row("Created", dash(b.CreatedAt))
	fmt.Fprintln(w, "S3 access:")
	crow := func(k, v string) { fmt.Fprintf(w, "  %-11s %s\n", k+":", v) }
	crow("Endpoint", dash(b.S3Endpoint))
	crow("Bucket", b.Name)
	crow("Region", dash(b.RegionCode))
	if b.PublicEndpoint != "" {
		crow("Public URL", b.PublicEndpoint)
	}
	if b.S3AccessKey == "" && b.S3SecretKey == "" {
		crow("Credentials", "not available yet (the bucket is "+dash(b.State)+")")
		return
	}
	secret := func(s string) string {
		if reveal || s == "" {
			return dash(s)
		}
		return secretMask
	}
	crow("Access key", secret(b.S3AccessKey))
	crow("Secret key", secret(b.S3SecretKey))
	if !reveal {
		fmt.Fprintln(w, "Show the access key and secret key with --reveal.")
	}
}

// bucketForJSON is b with the S3 keys masked as printBucket masks them,
// unless reveal.
func bucketForJSON(b api.Bucket, reveal bool) api.Bucket {
	b.S3AccessKey = hideValue(b.S3AccessKey, reveal)
	b.S3SecretKey = hideValue(b.S3SecretKey, reveal)
	return b
}

func setOrNone(s string) string {
	if strings.TrimSpace(s) == "" {
		return "none"
	}
	return "set"
}

// bucketCreateFlags are the flags of `buckets create`.
type bucketCreateFlags struct {
	label, project, compute, region, disk string
	usage, pool, public, yes              bool
}

func (d bucketsDeps) newCreateCmd() *cobra.Command {
	var f bucketCreateFlags
	cmd := &cobra.Command{
		Use:   "create [--label L] (--compute NAME | --usage --region R | --pool) [--project P] [--public] [--disk SIZE]",
		Short: "Create a bucket",
		Long: "Create an S3-compatible bucket. Lyngbak names it; --label is how you tell it\n" +
			"apart (default \"bucket\").\n\n" +
			"Placement, exactly one of:\n" +
			"  --compute NAME     Use disk of a compute you own (adds nothing to the bill).\n" +
			"  --usage            Usage Billing: charged for the data it holds, measured\n" +
			"                     hourly. Needs --region (also $LYNGBAK_REGION).\n" +
			"  --pool             An enterprise contract's workspace pool.\n\n" +
			"  --disk SIZE        Most it may hold: GiB, or with a unit (500Mi, 10Gi).\n" +
			"                     Default 0.1Gi.\n" +
			"  --project P        Assign it to a project (never inferred otherwise).\n" +
			"  --public           Anyone can read its objects over HTTPS.\n\n" +
			"On Usage Billing the cost is shown and confirmed; --yes skips the prompt\n" +
			"(required without a terminal).",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.create(cmd, f)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.label, "label", "bucket", "Display label")
	fl.StringVarP(&f.project, "project", "p", "", "Project name or UUID to assign the bucket to (also $LYNGBAK_PROJECT)")
	fl.StringVar(&f.compute, "compute", "", "Compute name or UUID whose disk the bucket uses")
	fl.BoolVar(&f.usage, "usage", false, "Usage Billing: no compute, charged for the data held")
	fl.StringVar(&f.region, "region", "", "Region for --usage or --pool (e.g. eu-east-1; also $LYNGBAK_REGION)")
	fl.BoolVar(&f.pool, "pool", false, "Place it in the enterprise workspace pool")
	fl.BoolVar(&f.public, "public", false, "Make its objects readable by anyone")
	fl.StringVar(&f.disk, "disk", "", "Most it may hold, e.g. 1 (GiB), 500Mi, 10Gi")
	fl.BoolVarP(&f.yes, "yes", "y", false, "Create without asking")
	return cmd
}

func (d bucketsDeps) create(cmd *cobra.Command, f bucketCreateFlags) error {
	placements := 0
	for _, set := range []bool{f.compute != "", f.usage, f.pool} {
		if set {
			placements++
		}
	}
	if placements != 1 {
		return exit.New(exit.CodeUsage, "choose where the bucket lives: --compute NAME, --usage --region REGION, or --pool")
	}
	label := strings.TrimSpace(f.label)
	if label == "" {
		return exit.New(exit.CodeUsage, "--label cannot be empty")
	}
	region := strings.TrimSpace(f.region)
	if region == "" && !cmd.Flags().Changed("region") {
		region = envvar.Get("LYNGBAK_REGION")
	}
	if f.compute != "" && cmd.Flags().Changed("region") {
		return exit.New(exit.CodeUsage, "--region is for --usage or --pool; a bucket on a compute lives in the compute's region")
	}
	if f.usage && region == "" {
		return exit.New(exit.CodeUsage, "--usage requires --region (e.g. --region eu-east-1)")
	}
	req := api.CreateBucketRequest{Label: label, Visibility: api.BucketPrivate}
	if f.public {
		req.Visibility = api.BucketPublic
	}
	disk := 0.1
	if f.disk != "" {
		gib, err := parseDiskGiB(f.disk)
		if err != nil {
			return err
		}
		disk = gib
		req.DiskSize = &gib
	}

	ctx, client, err := d.session(cmd)
	if err != nil {
		return err
	}
	if ident := explicitProject(f.project); ident != "" {
		ps, err := client.ListProjects(ctx)
		if err != nil {
			return err
		}
		p, err := matchProject(ps, ident, func() string { return boundWorkspaceLabel(client) })
		if err != nil {
			return err
		}
		req.ProjectID = p.UUID
	}

	errOut := cmd.ErrOrStderr()
	switch {
	case f.compute != "":
		resources, err := client.ListResources(ctx)
		if err != nil {
			return err
		}
		r, err := findCompute(resources, f.compute, boundWorkspaceLabel(client))
		if err != nil {
			return err
		}
		req.ResourceID = r.UUID
		fmt.Fprintf(errOut, "The bucket uses up to %s of compute %s's disk; it adds nothing to the bill.\n", formatGiB(disk), r.Name)
	case f.usage:
		req.Billing, req.RegionCode = "pay_per_use", region
		summary := fmt.Sprintf("About to create bucket %q on Usage Billing in %s, holding up to %s.\n"+
			"It is charged for the data it holds, measured every hour (%s per GiB).\n%s",
			label, region, formatGiB(disk), priceNotAvailable, minimumNote)
		if err := confirmSpend(summary, "Create this bucket?", f.yes, d.interactive, cmd.InOrStdin(), errOut); err != nil {
			return err
		}
	case f.pool:
		req.Billing, req.RegionCode = "workspace_pool", region
	}
	if f.public {
		fmt.Fprintln(errOut, "The bucket is public: anyone can read its objects at its public URL.")
	}

	b, err := client.CreateBucket(ctx, req)
	if err != nil {
		return maybeDone(err, "created", "lyngbak buckets")
	}
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Created bucket %s (label %q, %s, %s, state: %s).\n", b.Name, b.Label, visibilityLabel(b.Visibility), bucketPlacement(*b), dash(b.State))
	fmt.Fprintf(out, "Show its endpoint and credentials with: lyngbak buckets get %s --reveal\n", b.Name)
	return nil
}

// parseDiskGiB reads a disk size: a plain number of GiB, or a number with
// Gi/G/GiB or Mi/M/MiB.
func parseDiskGiB(s string) (float64, error) {
	raw := strings.TrimSpace(s)
	num, scale := raw, 1.0
	lower := strings.ToLower(raw)
	for _, u := range []struct {
		suffix string
		scale  float64
	}{{"gib", 1}, {"gi", 1}, {"g", 1}, {"mib", 1.0 / 1024}, {"mi", 1.0 / 1024}, {"m", 1.0 / 1024}} {
		if strings.HasSuffix(lower, u.suffix) {
			num, scale = strings.TrimSpace(raw[:len(raw)-len(u.suffix)]), u.scale
			break
		}
	}
	v, err := strconv.ParseFloat(num, 64)
	if err != nil || v <= 0 {
		return 0, exit.New(exit.CodeUsage, fmt.Sprintf("invalid --disk %q; expected a size such as 1 (GiB), 500Mi or 10Gi", s))
	}
	return v * scale, nil
}

// bucketUpdateFlags are the flags of `buckets update`.
type bucketUpdateFlags struct {
	label, project, disk            string
	noProject, public, private, yes bool
}

func (d bucketsDeps) newUpdateCmd() *cobra.Command {
	var f bucketUpdateFlags
	cmd := &cobra.Command{
		Use:   "update BUCKET [--label L] [--project P | --no-project] [--public | --private] [--disk SIZE]",
		Short: "Change a bucket's label, project, visibility or disk size",
		Long: "Change a bucket's settings; only the flags given change.\n\n" +
			"Making a bucket public lets anyone read its objects, so it asks first.\n" +
			"Growing the disk size of a bucket on Usage Billing raises how much it may be\n" +
			"charged for, so it asks too, as does shrinking the disk size. --yes skips the\n" +
			"prompts (required without a terminal). The disk size cannot go below the data\n" +
			"the bucket holds.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return d.update(cmd, args[0], f)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.label, "label", "", "New display label")
	fl.StringVarP(&f.project, "project", "p", "", "Project name or UUID to assign the bucket to")
	fl.BoolVar(&f.noProject, "no-project", false, "Unassign the bucket from its project")
	fl.BoolVar(&f.public, "public", false, "Make its objects readable by anyone")
	fl.BoolVar(&f.private, "private", false, "Make it private")
	fl.StringVar(&f.disk, "disk", "", "New disk size, e.g. 1 (GiB), 500Mi, 10Gi")
	fl.BoolVarP(&f.yes, "yes", "y", false, "Apply without asking")
	return cmd
}

func (d bucketsDeps) update(cmd *cobra.Command, ident string, f bucketUpdateFlags) error {
	if f.public && f.private {
		return exit.New(exit.CodeUsage, "--public and --private cannot be combined")
	}
	if f.noProject && f.project != "" {
		return exit.New(exit.CodeUsage, "--project and --no-project cannot be combined")
	}
	var req api.UpdateBucketRequest
	if cmd.Flags().Changed("label") {
		l := strings.TrimSpace(f.label)
		if l == "" {
			return exit.New(exit.CodeUsage, "--label cannot be empty")
		}
		req.Label = &l
	}
	var disk float64
	if f.disk != "" {
		gib, err := parseDiskGiB(f.disk)
		if err != nil {
			return err
		}
		disk = gib
	}
	if !cmd.Flags().Changed("label") && f.project == "" && !f.noProject && !f.public && !f.private && f.disk == "" {
		return exit.New(exit.CodeUsage, "nothing to change; pass --label, --project, --no-project, --public, --private or --disk")
	}

	ctx, client, b, err := d.target(cmd, ident)
	if err != nil {
		return err
	}
	projects := projectNames(ctx, client)
	var changes []string
	if req.Label != nil {
		if *req.Label == b.Label {
			req.Label = nil
		} else {
			changes = append(changes, fmt.Sprintf("label %q → %q", b.Label, *req.Label))
		}
	}
	switch {
	case f.project != "":
		ps, err := client.ListProjects(ctx)
		if err != nil {
			return err
		}
		p, err := matchProject(ps, f.project, func() string { return boundWorkspaceLabel(client) })
		if err != nil {
			return err
		}
		if !strings.EqualFold(p.UUID, b.ProjectID) {
			req.ProjectID = p.UUID
			changes = append(changes, fmt.Sprintf("project %s → %s", bucketProject(projects, b.ProjectID), p.Name))
		}
	case f.noProject && b.ProjectID != "":
		req.ClearProject = true
		changes = append(changes, fmt.Sprintf("project %s → none", bucketProject(projects, b.ProjectID)))
	}
	makePublic := f.public && !b.Public()
	switch {
	case makePublic:
		req.Visibility = api.BucketPublic
		changes = append(changes, "visibility private → public")
	case f.private && b.Public():
		req.Visibility = api.BucketPrivate
		changes = append(changes, "visibility public → private")
	}
	growsUsage, shrinks := false, false
	if f.disk != "" {
		newBytes := int64(disk * (1 << 30))
		switch {
		case newBytes < b.UsageBytes:
			return exit.New(exit.CodeUsage, fmt.Sprintf("bucket %s holds %s; the disk size cannot go below that", b.Name, humanBytes(b.UsageBytes)))
		case newBytes != b.QuotaBytes:
			req.DiskSize = &disk
			changes = append(changes, fmt.Sprintf("disk %s → %s", humanBytes(b.QuotaBytes), humanBytes(newBytes)))
			growsUsage = b.Billing == "pay_per_use" && newBytes > b.QuotaBytes
			shrinks = newBytes < b.QuotaBytes
		}
	}
	out := cmd.OutOrStdout()
	if req.Empty() {
		fmt.Fprintf(out, "Bucket %s already has these settings; nothing to change.\n", b.Name)
		return nil
	}

	if makePublic {
		if err := confirmDestructive(cmd, client, d.interactive, f.yes, destructive{
			verb: "make", what: fmt.Sprintf("bucket %s", b.Name), prep: "public,", target: "readable by anyone",
			items: []string{"every object, current and future, can be read over HTTPS without credentials"},
		}); err != nil {
			return err
		}
	}
	if shrinks {
		if err := confirmDestructive(cmd, client, d.interactive, f.yes, destructive{
			verb: "resize", what: fmt.Sprintf("bucket %s", b.Name), prep: "down", target: fmt.Sprintf("from %s to %s", humanBytes(b.QuotaBytes), humanBytes(int64(disk*(1<<30)))),
			items: []string{"uploads fail once the bucket holds the new size"},
		}); err != nil {
			return err
		}
	}
	if growsUsage {
		summary := fmt.Sprintf("Bucket %s is on Usage Billing: it may then hold up to %s, charged for the data it holds, measured every hour (%s per GiB).",
			b.Name, formatGiB(disk), priceNotAvailable)
		if err := confirmSpend(summary, "Apply this change?", f.yes, d.interactive, cmd.InOrStdin(), cmd.ErrOrStderr()); err != nil {
			return err
		}
	}
	if _, err := client.UpdateBucket(ctx, b.UUID, req); err != nil {
		return maybeDone(err, "changed", "lyngbak buckets get "+b.Name)
	}
	fmt.Fprintf(out, "Updated bucket %s: %s.\n", b.Name, strings.Join(changes, "; "))
	return nil
}

func (d bucketsDeps) newDeleteCmd() *cobra.Command {
	var yes bool
	cmd := &cobra.Command{
		Use:     "delete BUCKET",
		Aliases: []string{"remove"},
		Short:   "Permanently delete a bucket and every object in it",
		Long: "Permanently delete a bucket with every object in it. This cannot be undone.\n\n" +
			"You are asked to type the bucket's name to confirm. Pass --yes to skip the\n" +
			"prompt (required when there is no terminal, e.g. in CI).\n\n" +
			"To delete objects, not the bucket, use: lyngbak buckets rm BUCKET/KEY",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.Contains(strings.TrimSuffix(args[0], "/"), "/") {
				return exit.New(exit.CodeUsage, "buckets delete takes a bucket; to delete objects use: lyngbak buckets rm BUCKET/KEY")
			}
			ctx, client, b, err := d.target(cmd, strings.TrimSuffix(args[0], "/"))
			if err != nil {
				return err
			}
			errOut := cmd.ErrOrStderr()
			fmt.Fprintf(errOut, "About to permanently delete bucket %s and every object in it.\n", b.Name)
			fmt.Fprintf(errOut, "  Workspace: %s\n", boundWorkspaceLabel(client))
			fmt.Fprintf(errOut, "  Label:     %s\n", dash(b.Label))
			fmt.Fprintf(errOut, "  Holds:     %s in %s\n", bucketUsage(b), bucketObjectCount(b))
			if err := confirmTypedName(cmd.InOrStdin(), errOut, d.interactive, yes, "bucket", b.Name); err != nil {
				return err
			}
			if err := client.DeleteBucket(ctx, b.UUID); err != nil {
				return maybeDone(err, "deleted", "lyngbak buckets")
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted bucket %s.\n", b.Name)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Delete without the confirmation prompt")
	return cmd
}

// bucketDoc is one of a bucket's access documents: the JSON policy or the
// XML ACL.
type bucketDoc struct {
	cmd, noun, format string
	current           func(api.Bucket) string
	validate          func([]byte) error
	public            func(string) bool
	put               func(ctx context.Context, c *api.Client, uuid, doc string) error
	del               func(ctx context.Context, c *api.Client, uuid string) error
}

var bucketPolicyDoc = bucketDoc{
	cmd: "policy", noun: "policy", format: "JSON",
	current: func(b api.Bucket) string { return b.Policy },
	validate: func(b []byte) error {
		if !json.Valid(b) {
			return errors.New("not valid JSON")
		}
		return nil
	},
	public: policyGrantsAnonymous,
	put: func(ctx context.Context, c *api.Client, uuid, doc string) error {
		_, err := c.PutBucketPolicy(ctx, uuid, doc)
		return err
	},
	del: func(ctx context.Context, c *api.Client, uuid string) error { return c.DeleteBucketPolicy(ctx, uuid) },
}

var bucketACLDoc = bucketDoc{
	cmd: "acl", noun: "ACL", format: "XML",
	current:  func(b api.Bucket) string { return b.ACL },
	validate: validXML,
	public:   aclGrantsAnonymous,
	put: func(ctx context.Context, c *api.Client, uuid, doc string) error {
		_, err := c.PutBucketACL(ctx, uuid, doc)
		return err
	},
	del: func(ctx context.Context, c *api.Client, uuid string) error { return c.DeleteBucketACL(ctx, uuid) },
}

// policyGrantsAnonymous reports a policy with an Allow statement whose
// principal is everyone: "*", {"AWS": "*"} or a list holding "*".
func policyGrantsAnonymous(doc string) bool {
	var p struct {
		Statement json.RawMessage
	}
	if json.Unmarshal([]byte(doc), &p) != nil {
		return false
	}
	type statement struct {
		Effect    string
		Principal any
	}
	var stmts []statement
	if json.Unmarshal(p.Statement, &stmts) != nil {
		var one statement
		if json.Unmarshal(p.Statement, &one) != nil {
			return false
		}
		stmts = []statement{one}
	}
	for _, st := range stmts {
		if strings.EqualFold(st.Effect, "Allow") && isEveryone(st.Principal) {
			return true
		}
	}
	return false
}

func isEveryone(principal any) bool {
	switch v := principal.(type) {
	case string:
		return v == "*"
	case []any:
		for _, e := range v {
			if isEveryone(e) {
				return true
			}
		}
	case map[string]any:
		for _, e := range v {
			if isEveryone(e) {
				return true
			}
		}
	}
	return false
}

// aclGrantsAnonymous reports an access control policy with a grant to the
// AllUsers or AuthenticatedUsers group.
func aclGrantsAnonymous(doc string) bool {
	dec := xml.NewDecoder(strings.NewReader(doc))
	inURI := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		switch t := tok.(type) {
		case xml.StartElement:
			inURI = t.Name.Local == "URI"
		case xml.EndElement:
			inURI = false
		case xml.CharData:
			if !inURI {
				continue
			}
			uri := strings.TrimSpace(string(t))
			if strings.HasSuffix(uri, "/AllUsers") || strings.HasSuffix(uri, "/AuthenticatedUsers") {
				return true
			}
		}
	}
}

// validXML reports text that is not a single well-formed XML document.
func validXML(b []byte) error {
	dec := xml.NewDecoder(bytes.NewReader(b))
	root := false
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("not valid XML: %w", err)
		}
		if _, ok := tok.(xml.StartElement); ok {
			root = true
		}
	}
	if !root {
		return errors.New("not valid XML: no element")
	}
	return nil
}

func (d bucketsDeps) newPolicyCmd() *cobra.Command {
	return d.newDocCmd(bucketPolicyDoc,
		"Show, set or delete a bucket's policy",
		"Without a flag, print the bucket's S3 bucket policy (JSON). --file sets it\n"+
			"from a file (\"-\" reads stdin), replacing any current policy, and asks first\n"+
			"when the policy allows anyone (Principal \"*\"); --delete removes it after\n"+
			"asking. --yes skips the prompt.")
}

func (d bucketsDeps) newACLCmd() *cobra.Command {
	return d.newDocCmd(bucketACLDoc,
		"Show, set or delete a bucket's ACL",
		"Without a flag, print the bucket's S3 access control policy (XML). --file\n"+
			"sets it from a file (\"-\" reads stdin), replacing any current ACL, and asks\n"+
			"first when it grants the AllUsers or AuthenticatedUsers group; --delete\n"+
			"removes it after asking. --yes skips the prompt.")
}

func (d bucketsDeps) newDocCmd(doc bucketDoc, short, long string) *cobra.Command {
	var file string
	var del, yes bool
	cmd := &cobra.Command{
		Use:           doc.cmd + " BUCKET [--file F | --delete]",
		Short:         short,
		Long:          long,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if file != "" && del {
				return exit.New(exit.CodeUsage, "--file and --delete cannot be combined")
			}
			var text string
			if file != "" {
				var err error
				if text, err = readBucketDoc(file, cmd.InOrStdin(), doc); err != nil {
					return err
				}
			}
			ctx, client, b, err := d.target(cmd, args[0])
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			current := doc.current(b)
			switch {
			case file != "":
				if doc.public(text) {
					if err := confirmDestructive(cmd, client, d.interactive, yes, destructive{
						verb: "set", what: "a " + doc.noun, prep: "on", target: "bucket " + b.Name,
						items: []string{"it grants access to anyone, without credentials"},
					}); err != nil {
						return err
					}
				}
				if err := doc.put(ctx, client, b.UUID, text); err != nil {
					return maybeDone(err, "set", "lyngbak buckets "+doc.cmd+" "+b.Name)
				}
				verb := "Set"
				if strings.TrimSpace(current) != "" {
					verb = "Replaced"
				}
				fmt.Fprintf(out, "%s the %s of bucket %s.\n", verb, doc.noun, b.Name)
			case del:
				if strings.TrimSpace(current) == "" {
					fmt.Fprintf(out, "Bucket %s has no %s; nothing to delete.\n", b.Name, doc.noun)
					return nil
				}
				if err := confirmDestructive(cmd, client, d.interactive, yes, destructive{
					verb: "delete", what: "the " + doc.noun, target: "bucket " + b.Name,
					items: []string{"its default access rules apply afterwards"},
				}); err != nil {
					return err
				}
				if err := doc.del(ctx, client, b.UUID); err != nil {
					return maybeDone(err, "deleted", "lyngbak buckets "+doc.cmd+" "+b.Name)
				}
				fmt.Fprintf(out, "Deleted the %s of bucket %s.\n", doc.noun, b.Name)
			default:
				if strings.TrimSpace(current) == "" {
					fmt.Fprintf(out, "Bucket %s has no %s; set one with: lyngbak buckets %s %s --file FILE\n", b.Name, doc.noun, doc.cmd, b.Name)
					return nil
				}
				fmt.Fprintln(out, prettyDoc(current, doc))
			}
			return nil
		},
	}
	cmd.Flags().StringVarP(&file, "file", "f", "", "Set it from this "+doc.format+" file (\"-\" for stdin)")
	cmd.Flags().BoolVar(&del, "delete", false, "Delete it")
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "Skip the confirmation prompt")
	return cmd
}

func readBucketDoc(path string, in io.Reader, doc bucketDoc) (string, error) {
	src, label := in, "stdin"
	if path != "-" {
		f, err := os.Open(path)
		if err != nil {
			return "", exit.Wrap(exit.CodeUsage, fmt.Errorf("read --file: %w", err))
		}
		defer f.Close()
		src, label = f, path
	}
	data, err := io.ReadAll(io.LimitReader(src, maxBucketDocSize+1))
	if err != nil {
		return "", exit.Wrap(exit.CodeGeneral, fmt.Errorf("read %s: %w", label, err))
	}
	if len(data) > maxBucketDocSize {
		return "", exit.New(exit.CodeUsage, fmt.Sprintf("%s is larger than 1 MiB", label))
	}
	if strings.TrimSpace(string(data)) == "" {
		return "", exit.New(exit.CodeUsage, label+" is empty; to remove the "+doc.noun+" use --delete")
	}
	if err := doc.validate(data); err != nil {
		return "", exit.New(exit.CodeUsage, fmt.Sprintf("%s: %v", label, err))
	}
	return string(data), nil
}

// prettyDoc indents a JSON policy; an ACL is printed as stored.
func prettyDoc(s string, doc bucketDoc) string {
	if doc.format == "JSON" {
		var buf bytes.Buffer
		if json.Indent(&buf, []byte(s), "", "  ") == nil {
			return buf.String()
		}
	}
	return strings.TrimRight(s, "\n")
}
