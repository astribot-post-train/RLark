package container

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	nodeservermetrics "github.com/rlinf/rlark/apps/rlark/pkg/network/nodeserver"
)

func TestExchangeNetworkProbeClassifiesFailures(t *testing.T) {
	tests := []struct {
		name  string
		dial  func(context.Context) (net.Conn, error)
		serve func(net.Conn)
		want  observability.ProbeOutcome
	}{
		{name: "direct connection refused", dial: func(context.Context) (net.Conn, error) { return nil, errors.New("connection refused") }, want: observability.ProbeDialFailed},
		{name: "SSH channel open rejected", dial: func(context.Context) (net.Conn, error) { return nil, errors.New("SSH channel open failed") }, want: observability.ProbeDialFailed},
		{name: "target-side dial timeout", dial: func(context.Context) (net.Conn, error) { return nil, timeoutError{} }, want: observability.ProbeDialFailed},
		{name: "destination sidecar cannot reach echo workload", serve: func(conn net.Conn) {
			_, _ = readProbeHeader(conn)
			_ = observability.WriteProbeReady(conn, false)
		}, want: observability.ProbeTargetUnavailable},
		{name: "old sidecar response", serve: func(conn net.Conn) { _, _ = readProbeHeader(conn); _, _ = conn.Write([]byte("OLDMAGIC")) }, want: observability.ProbeUnconfirmed},
		{name: "invalid readiness magic", serve: func(conn net.Conn) { _, _ = readProbeHeader(conn); _, _ = conn.Write([]byte("NOTMAGIC")) }, want: observability.ProbeUnconfirmed},
		{name: "exchange reset", serve: func(conn net.Conn) {
			_, _ = readProbeHeader(conn)
			_ = observability.WriteProbeReady(conn, true)
			var request [22]byte
			_, _ = io.ReadFull(conn, request[:])
			_ = conn.Close()
		}, want: observability.ProbeDisconnected},
		{name: "invalid exchange response", serve: func(conn net.Conn) {
			_, _ = readProbeHeader(conn)
			_ = observability.WriteProbeReady(conn, true)
			var request [22]byte
			if _, err := io.ReadFull(conn, request[:]); err == nil {
				request[len(request)-1] ^= 0xff
				_, _ = conn.Write(request[:])
			}
		}, want: observability.ProbeFailed},
		{name: "busy target", serve: func(conn net.Conn) {
			_, _ = readProbeHeader(conn)
			_ = observability.WriteProbeReady(conn, true)
			var request [22]byte
			_, _ = io.ReadFull(conn, request[:])
			busy := make([]byte, 22)
			copy(busy, []byte{'R', 'L', 'A', 'R', 'K', 0})
			_, _ = conn.Write(busy)
		}, want: observability.ProbeBusy},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dial := tt.dial
			if tt.serve != nil {
				dial = func(context.Context) (net.Conn, error) {
					client, server := net.Pipe()
					go func() { defer func() { _ = server.Close() }(); tt.serve(server) }()
					return client, nil
				}
			}
			result := exchangeNetworkProbe(context.Background(), dial, "127.0.0.1")
			require.Equal(t, tt.want, result.Outcome)
		})
	}
}

func TestExchangeNetworkProbeSeparatesSetupAndRTT(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = server.Close() }()
	go func() {
		defer func() { _ = client.Close() }()
		_, _ = readProbeHeader(client)
		time.Sleep(45 * time.Millisecond)
		_ = observability.WriteProbeReady(client, true)
		var request [22]byte
		if _, err := io.ReadFull(client, request[:]); err == nil {
			time.Sleep(35 * time.Millisecond)
			_, _ = client.Write(request[:])
		}
	}()
	result := exchangeNetworkProbe(context.Background(), func(context.Context) (net.Conn, error) { return server, nil }, "127.0.0.1")
	require.Equal(t, observability.ProbeSucceeded, result.Outcome)
	require.GreaterOrEqual(t, result.Connect, 40*time.Millisecond)
	require.GreaterOrEqual(t, result.RTT, 30*time.Millisecond)
	require.Less(t, result.RTT, result.Connect)
}

func TestExchangeNetworkProbeHonorsContextDeadline(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = client.Close() }()
	defer func() { _ = server.Close() }()
	go func() {
		_, _ = readProbeHeader(server)
		_ = observability.WriteProbeReady(server, true)
		time.Sleep(100 * time.Millisecond)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	result := exchangeNetworkProbe(ctx, func(context.Context) (net.Conn, error) { return client, nil }, "127.0.0.1")
	require.Equal(t, observability.ProbeTimedOut, result.Outcome)
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "target dial timed out" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

func readProbeHeader(conn net.Conn) (string, error) {
	var header strings.Builder
	for {
		var one [1]byte
		if _, err := io.ReadFull(conn, one[:]); err != nil {
			return header.String(), err
		}
		if one[0] == '\n' {
			return header.String(), nil
		}
		header.WriteByte(one[0])
	}
}

func directDialErrors(t *testing.T) float64 {
	t.Helper()
	families, err := ctrlmetrics.Registry.Gather()
	require.NoError(t, err)
	for _, family := range families {
		if family.GetName() != "rlark_nodeserver_dial_total" {
			continue
		}
		for _, metric := range family.GetMetric() {
			labels := map[string]string{}
			for _, label := range metric.GetLabel() {
				labels[label.GetName()] = label.GetValue()
			}
			if labels["type"] == "direct" && labels["status"] == "error" {
				return metric.GetCounter().GetValue()
			}
		}
	}
	return 0
}

func TestProbeDialsStayOutOfBusinessDialMetrics(t *testing.T) {
	_ = nodeservermetrics.Metrics()
	adapter := &containerNetworkAdapter{globalNamespace: "local", enableSameClusterDirect: true}
	target := v1alpha1.DomainPodInfo{GlobalNamespace: "local", LocalIP: "127.0.0.1"}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	before := directDialErrors(t)
	probeDial, err := adapter.containerDial(ctx, nil, target, "domain", ignoreProbeDial)
	require.NoError(t, err)
	if conn, err := probeDial(ctx); err == nil {
		_ = conn.Close()
		t.Skip("port 5700 accepts connections on this host")
	}
	require.Equal(t, before, directDialErrors(t))

	businessDial, err := adapter.containerDial(ctx, nil, target, "domain", recordBusinessDial)
	require.NoError(t, err)
	_, _ = businessDial(ctx)
	require.Equal(t, before+1, directDialErrors(t))
}
