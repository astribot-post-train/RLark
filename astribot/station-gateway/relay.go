package main

import (
	"bufio"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"time"
)

// relayService is the relay this hub runs, as the document last declared it.
type relayService struct {
	serving  *discovery
	listener net.Listener // nil while none is declared, or it could not listen
}

// follow makes the relay serve what is declared at the address, none for nil.
func (r *relayService) follow(declared *discovery, at string) error {
	if r.listener != nil && (r.listener.Addr().String() != at || !reflect.DeepEqual(r.serving, declared)) {
		_ = r.listener.Close()
		r.listener = nil
	}
	if declared == nil || r.listener != nil {
		return nil
	}
	listener, err := net.Listen("tcp", at)
	if err != nil {
		return fmt.Errorf("the relay cannot listen at %s: %w", at, err)
	}
	r.serving, r.listener = declared, listener
	go declared.serve(listener)
	return nil
}

// serve relays every connection the listener takes until it is closed.
func (d *discovery) serve(listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go d.relay(conn, attached())
	}
}

// relay connects a peer of the tunnel to a host of the discovery networks,
// so the management plane logs in from where the accounts are kept and no
// account comes to this node. Targets outside the networks and ports of the
// document are refused. The peer's first line says who asks, and for what.
func (d *discovery) relay(conn net.Conn, attached []netip.Prefix) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	reader := bufio.NewReaderSize(conn, 256)
	line, err := reader.ReadSlice('\n')
	if err != nil {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	fields := strings.Fields(string(line))
	switch {
	case len(fields) == 3 && fields[0] == "gateway":
		d.relayForGateway(conn, reader, fields[1], fields[2], attached)
	case len(fields) == 1:
		d.relayForController(conn, reader, fields[0], attached)
	}
}

// relayForGateway serves the Gateway, which proves itself with the site's token and is told of no failure.
func (d *discovery) relayForGateway(conn net.Conn, reader *bufio.Reader, token, target string, attached []netip.Prefix) {
	if subtle.ConstantTimeCompare([]byte(token), []byte(d.RelayToken)) != 1 {
		return
	}
	if far, err := d.dial(target, slices.Concat(d.Ports, d.sshPorts()), attached); err == nil {
		pipe(conn, reader, far)
	}
}

// relayForController serves station-controller, whose line carries no token:
// only the configured controller tunnel address may use it.
func (d *discovery) relayForController(conn net.Conn, reader *bufio.Reader, target string, attached []netip.Prefix) {
	if from, _, _ := net.SplitHostPort(conn.RemoteAddr().String()); from != d.RelayFrom {
		return
	}
	far, err := d.dial(target, d.Ports, attached)
	switch {
	case errors.Is(err, errOutsideDiscovery):
		_, _ = io.WriteString(conn, "refused\n")
	case err != nil:
		_, _ = io.WriteString(conn, "unreachable\n")
	default:
		pipe(conn, reader, far)
	}
}

var errOutsideDiscovery = errors.New("target is outside the discovery ports or networks")

// dial connects to the target when it is at one of the ports and in the discovery networks.
func (d *discovery) dial(raw string, ports []int, attached []netip.Prefix) (net.Conn, error) {
	target, err := netip.ParseAddrPort(raw)
	if err != nil || !target.Addr().Is4() || !slices.Contains(ports, int(target.Port())) {
		return nil, errOutsideDiscovery
	}
	networks, err := d.networks(attached)
	reachable := func(prefix netip.Prefix) bool { return prefix.Contains(target.Addr()) }
	if err != nil || !slices.ContainsFunc(networks, reachable) {
		return nil, errOutsideDiscovery
	}
	return net.DialTimeout("tcp", target.String(), 5*time.Second)
}

// pipe says the connection is made and carries it until either end closes.
func pipe(conn net.Conn, reader *bufio.Reader, far net.Conn) {
	defer far.Close()
	if _, err := io.WriteString(conn, "ok\n"); err != nil {
		return
	}
	go func() { _, _ = io.Copy(far, reader); _ = far.Close() }()
	_, _ = io.Copy(conn, far)
}
