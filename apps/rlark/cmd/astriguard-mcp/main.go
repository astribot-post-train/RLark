package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/mcp"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "astriguard-mcp: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("astriguard-mcp", flag.ContinueOnError)
	transport := fs.String("transport", "stdio", "MCP transport: stdio or http")
	listen := fs.String("listen", ":8762", "HTTP listen address (when --transport=http)")
	gatewayURL := fs.String("gateway-url", cmp.Or(os.Getenv("RLARK_GATEWAY_URL"), os.Getenv("RLARKCTL_URL")), "RLark Gateway base URL")
	tokenFile := fs.String("token-file", os.Getenv("RLARK_TOKEN_FILE"), "Optional file containing the Gateway Bearer token")
	assetsRoot := fs.String("robot-assets-root", cmp.Or(os.Getenv("ASTRIGUARD_ROBOT_ASSETS_ROOT"), mcp.DefaultRobotAssetsRoot), "Root directory of robot asset packs")
	if err := fs.Parse(args); err != nil {
		return err
	}

	token := cmp.Or(os.Getenv("RLARK_TOKEN"), os.Getenv("RLARKCTL_TOKEN"))
	if strings.TrimSpace(*tokenFile) != "" {
		data, err := os.ReadFile(*tokenFile)
		if err != nil {
			return fmt.Errorf("read token file: %w", err)
		}
		token = strings.TrimSpace(string(data))
	}

	gw, err := mcp.NewHTTPGatewayClient(*gatewayURL, token, nil)
	if err != nil {
		return err
	}
	assets := mcp.NewFSAssetIndex(*assetsRoot)
	server, err := mcp.NewServer(gw, assets)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	switch strings.ToLower(strings.TrimSpace(*transport)) {
	case "stdio":
		return server.ServeStdio(ctx, os.Stdin, os.Stdout)
	case "http":
		httpSrv := &http.Server{
			Addr:              *listen,
			Handler:           server.HTTPHandler(),
			ReadHeaderTimeout: 10 * time.Second,
		}
		errCh := make(chan error, 1)
		go func() {
			fmt.Fprintf(os.Stderr, "astriguard-mcp listening on %s (transport=http)\n", *listen)
			errCh <- httpSrv.ListenAndServe()
		}()
		select {
		case <-ctx.Done():
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return httpSrv.Shutdown(shutdownCtx)
		case err := <-errCh:
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}
			return err
		}
	default:
		return fmt.Errorf("unsupported transport %q: must be stdio or http", *transport)
	}
}
