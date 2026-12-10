package container

import (
	"net"
	"testing"

	"github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/network/nodeserver"
	"github.com/stretchr/testify/require"
)

func TestContainerNetworkRouteAnnotationIsOptIn(t *testing.T) {
	const relayAddress = "relay.example:22"
	adapter := NewContainerNetworkAdapter("agents-a", nil, nil, relayAddress, "", 4, true, false, "")
	t.Cleanup(func() { require.NoError(t, adapter.Close()) })
	conn, peer := net.Pipe()
	t.Cleanup(func() {
		require.NoError(t, conn.Close())
		require.NoError(t, peer.Close())
	})
	direct := observability.Route{Namespace: "agents-a", Node: "node", Transport: observability.DirectTCP, ID: "direct"}
	relay := observability.Route{Namespace: "agents-b", Node: "node", Transport: observability.SSHRelay, ID: observability.SSHRouteID(relayAddress)}
	directTarget := v1alpha1.DomainPodInfo{GlobalNamespace: direct.Namespace, Node: direct.Node}
	relayTarget := v1alpha1.DomainPodInfo{GlobalNamespace: relay.Namespace, Node: relay.Node}

	require.Same(t, conn, adapter.routedConnection(conn, directTarget, direct.Transport, direct.ID))
	require.Same(t, conn, adapter.routedConnection(conn, relayTarget, relay.Transport, relay.ID))

	adapter.ObserveRoutes()
	require.Equal(t, &nodeserver.RoutedConnection{Conn: conn, Route: direct}, adapter.routedConnection(conn, directTarget, direct.Transport, direct.ID))
	require.Equal(t, &nodeserver.RoutedConnection{Conn: conn, Route: relay}, adapter.routedConnection(conn, relayTarget, relay.Transport, relay.ID))
	require.Nil(t, adapter.routedConnection(nil, relayTarget, relay.Transport, relay.ID), "failed dials have no annotation")
}
