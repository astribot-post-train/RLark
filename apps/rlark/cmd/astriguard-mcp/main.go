package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/mcp"
)

type rlarkctlConfig struct {
	URL   string `json:"url"`
	Token string `json:"token,omitempty"`
}

// loadRLarkctlConfig mirrors rlarkctl's login file lookup so local MCP runs reuse
// the operator's existing Gateway URL and token without printing or copying secrets.
func loadRLarkctlConfig() (rlarkctlConfig, error) {
	var stored rlarkctlConfig
	file := os.Getenv("RLARKCTL_CONFIG")
	if file == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return stored, err
		}
		file = filepath.Join(dir, "rlarkctl", "config.json")
	}
	info, err := os.Stat(file)
	if errors.Is(err, os.ErrNotExist) {
		return stored, nil
	}
	if err != nil {
		return stored, err
	}
	if info.Mode().Perm()&0o077 != 0 {
		return stored, fmt.Errorf("%s holds a token and others may read it: chmod 600 it", file)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return stored, err
	}
	return stored, json.Unmarshal(data, &stored)
}

func resolveGatewayCredentials(flagURL, flagTokenFile string) (string, string, error) {
	stored, err := loadRLarkctlConfig()
	if err != nil {
		return "", "", err
	}
	gatewayURL := strings.TrimRight(cmp.Or(flagURL, stored.URL), "/")
	token := cmp.Or(os.Getenv("RLARK_TOKEN"), os.Getenv("RLARKCTL_TOKEN"))
	switch {
	case strings.TrimSpace(flagTokenFile) != "":
		data, err := os.ReadFile(flagTokenFile)
		if err != nil {
			return "", "", fmt.Errorf("read token file: %w", err)
		}
		token = strings.TrimSpace(string(data))
	case token == "" && gatewayURL != "" && gatewayURL == strings.TrimRight(stored.URL, "/"):
		// Reuse the saved login token only for the exact Gateway URL it was issued for.
		token = stored.Token
	}
	return gatewayURL, token, nil
}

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
	gatewayURL := fs.String("gateway-url", cmp.Or(os.Getenv("RLARK_GATEWAY_URL"), os.Getenv("RLARKCTL_URL")), "RLark Gateway base URL (defaults to rlarkctl login config)")
	tokenFile := fs.String("token-file", os.Getenv("RLARK_TOKEN_FILE"), "Optional file containing the Gateway Bearer token")
	assetsRoot := fs.String("robot-assets-root", cmp.Or(os.Getenv("ASTRIGUARD_ROBOT_ASSETS_ROOT"), mcp.DefaultRobotAssetsRoot), "Root directory of robot asset packs")
	if err := fs.Parse(args); err != nil {
		return err
	}

	resolvedURL, token, err := resolveGatewayCredentials(*gatewayURL, *tokenFile)
	if err != nil {
		return err
	}

	gw, err := mcp.NewHTTPGatewayClient(resolvedURL, token, nil)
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
