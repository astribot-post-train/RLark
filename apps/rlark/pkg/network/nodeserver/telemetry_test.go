package nodeserver

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/pkg/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
	"github.com/stretchr/testify/require"
)

func TestNodeServerBusinessRelayWrites(t *testing.T) {
	const (
		header = "tcp://target:8080?source=test\n"
		up     = "request payload"
		down   = "response payload"
	)
	route := observability.Route{Namespace: "agents-a", Node: "target-node", Transport: observability.DirectTCP, ID: "direct"}

	for _, tc := range []struct {
		name        string
		observe     bool
		upWritten   string
		downWritten string
	}{
		{name: "disabled forwards normally", upWritten: up, downWritten: down},
		{name: "enabled counts payload only", observe: true, upWritten: up, downWritten: down},
		{name: "enabled counts partial writes in both directions", observe: true, upWritten: up[:4], downWritten: down[:7]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sidecar := &telemetryRelayConn{input: strings.NewReader(header + up), writeLimit: len(tc.downWritten)}
			upstream := &telemetryRelayConn{input: strings.NewReader(down), writeLimit: len(tc.upWritten), header: header}
			s := NewNodeServer[PodCred](DefaultConfig(), nil, func(_ context.Context, _ PodCred, host string, query url.Values) (utils.Dial, error) {
				require.Equal(t, "target", host)
				require.Equal(t, "test", query.Get("source"))
				return func(context.Context) (net.Conn, error) {
					return &RoutedConnection{Conn: upstream, Route: route}, nil
				}, nil
			}, nil, nil, nil)

			var upBytes, downBytes atomic.Int64
			if tc.observe {
				s.ObserveBusiness(func(actual observability.Route) func(bool, int) {
					require.Equal(t, route, actual)
					require.Equal(t, header, upstream.output.String(), "the proxy handshake must already be written")
					return func(up bool, bytes int) {
						if up {
							upBytes.Add(int64(bytes))
						} else {
							downBytes.Add(int64(bytes))
						}
					}
				})
			}
			s.handleConnection(t.Context(), utils.NewWrapConn(sidecar), nil)

			require.Equal(t, header+tc.upWritten, upstream.output.String())
			require.Equal(t, tc.downWritten, sidecar.output.String())
			if tc.observe {
				require.EqualValues(t, len(tc.upWritten), upBytes.Load())
				require.EqualValues(t, len(tc.downWritten), downBytes.Load())
			}
		})
	}
}

type telemetryRelayConn struct {
	net.Conn
	input      *strings.Reader
	output     strings.Builder
	header     string
	writeLimit int
}

func (c *telemetryRelayConn) Read(p []byte) (int, error) {
	return c.input.Read(p)
}

func (c *telemetryRelayConn) Write(p []byte) (int, error) {
	if c.header != "" && c.output.Len() == 0 && string(p) == c.header {
		return c.output.Write(p)
	}
	if len(p) > c.writeLimit {
		n, err := c.output.Write(p[:c.writeLimit])
		return n, errors.Join(err, errors.New("connection failed after a partial write"))
	}
	return c.output.Write(p)
}

func (*telemetryRelayConn) SetReadDeadline(time.Time) error { return nil }
func (*telemetryRelayConn) Close() error                    { return nil }
