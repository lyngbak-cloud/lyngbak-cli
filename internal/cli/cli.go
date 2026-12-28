// Copyright (c) 2026 Lyngbak
// SPDX-License-Identifier: MIT
// Author: Chris Taraszka <chris@lyngbak.com>

// Package cli holds the Cobra command implementations of the Lyngbak CLI.
// Register mounts them on the root command.
package cli

import "github.com/spf13/cobra"

// Register attaches the CLI subcommands to root.
func Register(root *cobra.Command) {
	addOutputMode(root)
	root.AddCommand(newLoginCmd())
	root.AddCommand(newWhoamiCmd())
	root.AddCommand(newLogoutCmd())
	root.AddCommand(newWorkspaceCmd())
	root.AddCommand(newProjectCmd())
	root.AddCommand(newAppsCmd())
	root.AddCommand(newLinkCmd())
	root.AddCommand(newDeployCmd())
	root.AddCommand(newLogsCmd())
	root.AddCommand(newMetricsCmd())
	root.AddCommand(newPortsCmd())
	root.AddCommand(newDomainsCmd())
	root.AddCommand(newDeploymentsCmd())
	root.AddCommand(newSizesCmd())
	root.AddCommand(newVarsCmd())
	root.AddCommand(newSecretFilesCmd())
	root.AddCommand(newComputesCmd())
	root.AddCommand(newScaleCmd())
	root.AddCommand(newHealthChecksCmd())
	root.AddCommand(newCronjobsCmd())
	root.AddCommand(newAddonsCmd())
	root.AddCommand(newStacksCmd())
	root.AddCommand(newStaticCmd())
	root.AddCommand(newServicesCmd())
	root.AddCommand(newBucketsCmd())
	root.AddCommand(newPreviewsCmd())
	root.AddCommand(newBillingCmd())
	root.AddCommand(newApprovalsCmd())
	root.AddCommand(newCredentialsCmd())
	root.AddCommand(newWebhooksCmd())
	root.AddCommand(newLogReceiversCmd())
	root.AddCommand(newLogStorageCmd())
	root.AddCommand(newVPCsCmd())
	registerCompletion(root)
	installUsageErrors(root)
}
