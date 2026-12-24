package nodeadmission

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc"
)

// joinDocument waits for the document station-controller computes of the tunnel of a public code just given out.
func (svc Service) joinDocument(ctx context.Context, written *v1alpha1.NodeAdmission) (string, error) {
	for deadline := time.Now().Add(joinDocumentWait); ; {
		admission, err := typedobject.Get[v1alpha1.NodeAdmission](ctx, svc.admissions(written.Namespace), written.Name)
		if err != nil {
			return "", err
		}
		status := admission.Status
		if status.ObservedGeneration >= written.Generation && status.JoinConfig != "" {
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
func (svc Service) publicCommand(ctx context.Context, written *v1alpha1.NodeAdmission, join joinCode) (string, error) {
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
	peers := publicPeers(tunnel.Peers)
	var routes []string
	for _, peer := range peers {
		routes = append(routes, peer.AllowedIPs...)
	}
	relayed := func(allowed string) bool {
		prefix, err := netip.ParsePrefix(allowed)
		return err == nil && prefix.Contains(station)
	}
	if !slices.ContainsFunc(routes, relayed) {
		return "", errors.New("no hub with a public endpoint relays to Station API: give one relay in the SiteNetwork")
	}
	script, err := renderScript("public-join.sh.tmpl", struct {
		codeValues
		PrivateKey, TunnelAddress string
		MTU                       int
		Peers                     []tunneldoc.Peer
		Routes                    []string
	}{codeValues{stationAPI, join.caDigest, join.code}, join.privateKey, tunnel.Address, tunnel.MTU, peers, routes})
	if err != nil {
		return "", err
	}
	return "echo " + base64.StdEncoding.EncodeToString([]byte(script)) + " | base64 -d | sudo sh", nil
}

// publicPeers are the peers at public endpoints.
func publicPeers(peers []tunneldoc.Peer) []tunneldoc.Peer {
	return slices.DeleteFunc(peers, func(peer tunneldoc.Peer) bool {
		endpoint, err := netip.ParseAddrPort(peer.Endpoint)
		return err != nil || endpoint.Addr().IsPrivate()
	})
}
