package videorelay

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
)

// Command is rlark-tools' video-relay.
func Command() *cobra.Command {
	var listen, viewerRate string
	var config Config
	cmd := &cobra.Command{
		Use:   "video-relay",
		Short: "Pass the robots' H.264 video on to browsers, reading each watched stream once",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var err error
			if config.ViewerRate, err = parseRate(viewerRate); err != nil {
				return err
			}
			ctx, cancel := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer cancel()
			server := &http.Server{Addr: listen, Handler: newRelay(config).handler(), ReadHeaderTimeout: 10 * time.Second}
			context.AfterFunc(ctx, func() { server.Close() })
			if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&listen, "listen", "", "Address to serve on")
	cmd.Flags().StringVar(&config.Upstream, "upstream", "", "Relay to read from, ws://address:port (default: the robots themselves)")
	cmd.Flags().StringVar(&config.Reader, "reader", "", "Address of the relay that may read /stream/ here (default: none)")
	cmd.Flags().StringVar(&viewerRate, "viewer-rate", "", "What all viewers get together, such as 20mbit (default: no limit)")
	cmd.Flags().StringVar(&config.FleetOrigin, "fleet-origin", "", "Fleet's address, which answers who may watch /fleet/ cameras")
	cmd.Flags().StringVar(&config.RLarkOrigin, "rlark-origin", "", "RLark's address, which answers who may watch /rlark/ cameras")
	return cmd
}

// parseRate reads a rate written as tc writes it, in mbit; empty is 0, no limit.
func parseRate(rate string) (float64, error) {
	if rate == "" {
		return 0, nil
	}
	mbit, err := strconv.ParseFloat(strings.TrimSuffix(rate, "mbit"), 64)
	if err != nil || mbit <= 0 || !strings.HasSuffix(rate, "mbit") {
		return 0, fmt.Errorf("--viewer-rate %q is not a rate such as 20mbit", rate)
	}
	return mbit * 1e6, nil
}
