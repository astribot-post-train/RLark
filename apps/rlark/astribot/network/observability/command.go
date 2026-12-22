package observability

import (
	"net"
	"os/signal"
	"syscall"

	"github.com/spf13/cobra"
)

// EchoCommand is rlark-tools' network-probe-echo.
func EchoCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "network-probe-echo",
		Short: "Respond to fixed RLark diagnostic probes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, cancel := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer cancel()
			listener, err := net.Listen("tcp", ":"+ProbePort)
			if err != nil {
				return err
			}
			defer func() { _ = listener.Close() }()
			return ServeProbeEcho(ctx, listener)
		},
	}
}
