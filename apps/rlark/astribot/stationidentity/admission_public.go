package stationidentity

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// joinDocument waits for the document station-controller computes of the tunnel of a public code just given out.
func (svc AdmissionService) joinDocument(ctx context.Context, written *unstructured.Unstructured) (string, error) {
	for deadline := time.Now().Add(joinDocumentWait); ; {
		object, err := svc.Client.Resource(NodeAdmissionGVR).Namespace(written.GetNamespace()).Get(ctx, written.GetName(), metav1.GetOptions{})
		if err != nil {
			return "", err
		}
		status := typed[v1alpha1.NodeAdmission](object.Object).Status
		if status.ObservedGeneration >= written.GetGeneration() && status.JoinConfig != "" {
			return status.JoinConfig, nil
		}
		if !time.Now().Before(deadline) {
			return "", fmt.Errorf("station-controller has computed no tunnel for it in %s: %s", joinDocumentWait, status.Reason)
		}
		time.Sleep(joinDocumentStep)
	}
}

// How long the Gateway waits for station-controller's answer to a public code, and how often it looks.
var joinDocumentWait, joinDocumentStep = 30 * time.Second, time.Second

// publicCommand is the one line for a machine that reaches Station API no other way: it opens the code's tunnel, as
// station-controller computed it, first. The line is the code's secret whole; nothing in it is of use once the code is
// redeemed and its machine a node, or has expired.
func (svc AdmissionService) publicCommand(ctx context.Context, written *unstructured.Unstructured, join joinCode) (string, error) {
	document, err := svc.joinDocument(ctx, written)
	if err != nil {
		return "", err
	}
	var tunnel tunneldoc.NodeConfig
	if err := json.Unmarshal([]byte(document), &tunnel); err != nil {
		return "", err
	}
	stationAPI := svc.Bootstrap.TunnelAddress()
	host, _, err := net.SplitHostPort(stationAPI)
	if err != nil {
		return "", err
	}
	station, err := netip.ParseAddr(host)
	if err != nil {
		return "", err
	}
	config, routes := publicPeers(tunnel.Peers)
	relayed := func(allowed string) bool {
		prefix, err := netip.ParsePrefix(allowed)
		return err == nil && prefix.Contains(station)
	}
	if !slices.ContainsFunc(routes, relayed) {
		return "", errors.New("no hub with a public endpoint relays to Station API: give one relay in the SiteNetwork")
	}
	config = "[Interface]\nPrivateKey = " + join.privateKey + "\n" + config
	script, err := renderScript("public-join.sh.tmpl", struct {
		codeValues
		WireguardConfig, TunnelAddress string
		MTU                            int
		Routes                         string
	}{codeValues{stationAPI, join.caDigest, join.code}, config, tunnel.Address, tunnel.MTU, strings.Join(routes, " ")})
	if err != nil {
		return "", err
	}
	return "echo " + base64.StdEncoding.EncodeToString([]byte(script)) + " | base64 -d | sudo sh", nil
}

// publicPeers is the wg configuration of the peers at public endpoints, and the prefixes they relay.
func publicPeers(peers []tunneldoc.Peer) (config string, routes []string) {
	for _, peer := range peers {
		endpoint, err := netip.ParseAddrPort(peer.Endpoint)
		if err != nil || endpoint.Addr().IsPrivate() {
			continue
		}
		config += fmt.Sprintf("[Peer]\nPublicKey = %s\nEndpoint = %s\nAllowedIPs = %s\nPersistentKeepalive = %d\n",
			peer.PublicKey, peer.Endpoint, strings.Join(peer.AllowedIPs, ", "), peer.KeepaliveSeconds)
		routes = append(routes, peer.AllowedIPs...)
	}
	return config, routes
}
