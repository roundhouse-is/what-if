package cli

import (
	"github.com/spf13/cobra"

	"github.com/roundhouse-is/what-if/internal/mcpserver"
)

func newMCPCmd(flags *PersistentFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "mcp",
		Short: "Run MCP server over stdio",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc, err := loadService(flags)
			if err != nil {
				return err
			}
			defer func() { _ = svc.Close() }()
			return mcpserver.RunStdio(cmd.Context(), svc)
		},
	}
}

func newServeCmd(flags *PersistentFlags) *cobra.Command {
	var listen string

	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Run Streamable HTTP MCP server at /_/mcp",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc, err := loadService(flags)
			if err != nil {
				return err
			}
			defer func() { _ = svc.Close() }()
			return mcpserver.ServeHTTP(cmd.Context(), svc, listen)
		},
	}

	cmd.Flags().StringVar(&listen, "listen", "127.0.0.1:8790", "HTTP listen address")
	return cmd
}
