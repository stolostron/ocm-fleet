package cli

import (
	"github.com/spf13/cobra"

	"github.com/stolostron/ocm-fleet/server/internal/bootstrap"
)

// Option extends the resource-manager CLI for bundle binaries built by
// out-of-tree extensions.
type Option func(*cliOptions)

type cliOptions struct {
	serveOpts []bootstrap.Option
	commands  []*cobra.Command
}

// WithServeOptions passes composition options to `resource-manager serve`,
// letting a bundle binary inject its add-on assembly.
func WithServeOptions(opts ...bootstrap.Option) Option {
	return func(o *cliOptions) { o.serveOpts = append(o.serveOpts, opts...) }
}

// WithCommands appends top-level commands to the CLI, such as helper
// commands an extension's child processes invoke.
func WithCommands(cmds ...*cobra.Command) Option {
	return func(o *cliOptions) { o.commands = append(o.commands, cmds...) }
}

// New returns the root command for the resource manager server.
func New(opts ...Option) *cobra.Command {
	o := &cliOptions{}
	for _, opt := range opts {
		opt(o)
	}
	root := &cobra.Command{
		Use:   "resource-manager",
		Short: "API and orchestration server for OCM Fleet",
	}

	root.AddCommand(newServeCmd(o.serveOpts...))
	root.AddCommand(o.commands...)

	return root
}
