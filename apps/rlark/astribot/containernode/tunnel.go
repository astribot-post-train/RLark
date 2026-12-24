package containernode

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/netinterface"
)

// runTunnel is the tunnel unit of an admitted machine (lib-tunnel.sh, tunnel_service)
// with no systemd: its ExecStartPre, the ExecStartPre lines of its drop-ins
// (the keeper's trial guard), and Restart=always with RestartSec=2, which the
// keeper relies on after it stops the program to put a new one in its place.
func (m *machine) runTunnel(ctx context.Context) error {
	program := filepath.Join(m.root, "/opt/rlark/bin/station-gateway")
	for ; ctx.Err() == nil; sleep(ctx, 2*time.Second) {
		if err := m.prepareTunnel(ctx); err != nil {
			slog.Warn("prepare the tunnel service", "error", err)
			continue
		}
		gateway := exec.CommandContext(ctx, program, "--config", "/etc/rlark/station/bootstrap.json",
			"--computed-config", "/run/station-network/config.json", "--identity-file", "/run/station-observation/identity.json",
			"--observation-file", "/run/station-observation/wireguard.json", "--prune-routes", "--hosts-file", "/etc/hosts",
			"--resolv-file", "/etc/rlark/station/resolv.conf")
		gateway.Stdout, gateway.Stderr = os.Stderr, os.Stderr
		// Marked like a container, so a restarted agent kills a gateway an
		// agent that crashed left behind instead of running a second one.
		gateway.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		gateway.Env = append(os.Environ(), markerVariable+"=tunnel")
		gateway.Cancel = func() error { return gateway.Process.Signal(syscall.SIGTERM) }
		gateway.WaitDelay = 10 * time.Second
		slog.Warn("station-gateway ended", "error", gateway.Run())
	}
	return nil
}

// prepareTunnel runs what the unit and its drop-ins run before each start; a
// failure fails the start, as systemd's does.
func (m *machine) prepareTunnel(ctx context.Context) error {
	network := filepath.Join(m.root, "/run/station-network")
	if err := os.MkdirAll(filepath.Join(m.root, "/run/station-observation"), 0755); err != nil {
		return err
	}
	if err := os.MkdirAll(network, 0755); err != nil {
		return err
	}
	// station-agent, which writes the computed configuration there, runs as 65532.
	if err := os.Chown(network, 65532, -1); err != nil {
		return err
	}
	dropIns, _ := filepath.Glob(filepath.Join(m.root, "/etc/systemd/system/rlark-station-gateway.service.d/*.conf"))
	for _, dropIn := range dropIns {
		commands, err := preStartCommands(dropIn)
		if err != nil {
			return err
		}
		for _, command := range commands {
			if output, err := exec.CommandContext(ctx, "/bin/sh", "-c", command).CombinedOutput(); err != nil {
				return fmt.Errorf("%s: ExecStartPre: %v: %s", filepath.Base(dropIn), err, output)
			}
		}
	}
	return nil
}

// preStartCommands are the ExecStartPre lines of a unit's drop-in, for a shell:
// systemd's "$$" is a literal "$", and the shell parses the rest of the line.
func preStartCommands(dropIn string) ([]string, error) {
	data, err := os.ReadFile(dropIn)
	if err != nil {
		return nil, err
	}
	var commands []string
	for line := range strings.SplitSeq(string(data), "\n") {
		if command, ok := strings.CutPrefix(strings.TrimSpace(line), "ExecStartPre="); ok && command != "" {
			commands = append(commands, strings.ReplaceAll(command, "$$", "$"))
		}
	}
	return commands, nil
}

// tunnelAddress waits for the tunnel interface's IPv4 address: the node's
// InternalIP, the only one the site's other members reach it at.
func (m *machine) tunnelAddress(ctx context.Context) (string, error) {
	for waited := false; ; waited = true {
		if address, err := netinterface.IPv4Address(m.cfg.TunnelInterface); err == nil {
			return address, nil
		}
		if !waited {
			slog.Info("waiting for an address", "interface", m.cfg.TunnelInterface)
		}
		if sleep(ctx, time.Second) != nil {
			return "", ctx.Err()
		}
	}
}
