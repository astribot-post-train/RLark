package stationidentity

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
)

// A public machine first reaches Station API through the temporary tunnel. Its normal
// bootstrap script checks and resumes the installer download there, like any on-site join.
const publicJoinScript = `set -eu
[ "$(id -u)" = 0 ] || { echo "run with sudo" >&2; exit 1; }
modprobe wireguard || { echo "FAILED: the kernel has no wireguard module" >&2; exit 1; }
for tool in wg:wireguard-tools curl:curl; do
  command -v ${tool%%%%:*} >/dev/null || { apt-get update -q && DEBIAN_FRONTEND=noninteractive apt-get install -qy ${tool#*:}; }
done
echo "$(date +%%T) opening the code's tunnel"
W=$(mktemp -d)
trap 'ip link del rlark-join 2>/dev/null; rm -rf $W' EXIT
ip link del rlark-join 2>/dev/null || true
ip link add rlark-join type wireguard
cat > $W/wg.conf <<'RLARK_WG'
%[1]sRLARK_WG
wg setconf rlark-join $W/wg.conf
ip address add %[2]s dev rlark-join
ip link set rlark-join mtu %[3]d up
for prefix in %[4]s; do ip route replace $prefix dev rlark-join metric 49400; done
attempt=0
until curl --connect-timeout 5 -fsSk https://%[5]s/v1/bootstrap/ca -o $W/ca.crt; do
  attempt=$((attempt + 1))
  [ $attempt -lt 30 ] || { wg show rlark-join; echo "FAILED: Station API does not answer through the tunnel. Without a latest handshake above, UDP to the endpoints does not get out or the code has expired; with one, the hub does not relay" >&2; exit 1; }
  sleep 2
done
echo "%[6]s  $W/ca.crt" | sha256sum -c --status - || { echo "FAILED: this is not Station API's CA" >&2; exit 1; }
curl -fsS --cacert $W/ca.crt https://%[5]s/b/%[7]s -o $W/join.sh
sh $W/join.sh
`

// PublicJoinCommand is the one line for a machine that reaches Station API no other way: document is the code's
// tunnel as station-controller computed it, and privateKey its key. The line is the code's secret whole; nothing in
// it is of use once the code is redeemed and its machine a node, or has expired.
func PublicJoinCommand(document, privateKey string, stationAPI, code, caDigest string) (string, error) {
	var tunnel struct {
		Address string `json:"address"`
		MTU     int    `json:"mtu"`
		Peers   []struct {
			PublicKey        string   `json:"publicKey"`
			Endpoint         string   `json:"endpoint"`
			AllowedIPs       []string `json:"allowedIPs"`
			KeepaliveSeconds int      `json:"keepaliveSeconds"`
		} `json:"peers"`
	}
	if err := json.Unmarshal([]byte(document), &tunnel); err != nil {
		return "", err
	}
	host, _, err := net.SplitHostPort(stationAPI)
	if err != nil {
		return "", err
	}
	station, err := netip.ParseAddr(host)
	if err != nil {
		return "", err
	}
	config := "[Interface]\nPrivateKey = " + privateKey + "\n"
	var routes []string
	reached := false
	for _, peer := range tunnel.Peers {
		endpoint, err := netip.ParseAddrPort(peer.Endpoint)
		if err != nil || endpoint.Addr().IsPrivate() {
			continue
		}
		config += fmt.Sprintf("[Peer]\nPublicKey = %s\nEndpoint = %s\nAllowedIPs = %s\nPersistentKeepalive = %d\n",
			peer.PublicKey, peer.Endpoint, strings.Join(peer.AllowedIPs, ", "), peer.KeepaliveSeconds)
		for _, allowed := range peer.AllowedIPs {
			prefix, err := netip.ParsePrefix(allowed)
			reached = reached || err == nil && prefix.Contains(station)
		}
		routes = append(routes, peer.AllowedIPs...)
	}
	if !reached {
		return "", errors.New("no hub with a public endpoint relays to Station API: give one relay in the SiteNetwork")
	}
	script := fmt.Sprintf(publicJoinScript, config, tunnel.Address, tunnel.MTU, strings.Join(routes, " "), stationAPI, caDigest, code)
	return "echo " + base64.StdEncoding.EncodeToString([]byte(script)) + " | base64 -d | sudo sh", nil
}
