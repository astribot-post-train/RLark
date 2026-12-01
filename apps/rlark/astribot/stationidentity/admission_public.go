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

// publicJoinScript is what a public code's line runs as root. The installer comes first, from its own URL, so that
// nothing large goes through the tunnel; then the code's tunnel (wg, whose routes give way to the machine's own
// tunnel's), through which the machine redeems the code as any other does. The tunnel ends with the script.
const publicJoinScript = `set -eu
[ "$(id -u)" = 0 ] || { echo "run with sudo" >&2; exit 1; }
modprobe wireguard || { echo "FAILED: the kernel has no wireguard module" >&2; exit 1; }
for tool in wg:wireguard-tools curl:curl; do
  command -v ${tool%%%%:*} >/dev/null || { apt-get update -q && DEBIAN_FRONTEND=noninteractive apt-get install -qy ${tool#*:}; }
done
B=/var/lib/rlark/bootstrap
mkdir -p $B
if [ "$(cat $B/bundle.sha256 2>/dev/null)" != %[1]s ]; then
  echo "$(date +%%T) loading the installer"
  bundle=$B/installer.bundle.tar
  attempt=0
  until curl -fSL --connect-timeout 20 -C - -o $bundle '%[2]s'; do
    attempt=$((attempt + 1))
    [ $attempt -lt 30 ] || { echo "FAILED: the installer did not load in 30 attempts" >&2; exit 1; }
    sleep 10
  done
  echo "%[1]s  $bundle" | sha256sum -c --status - || { rm -f $bundle; echo "FAILED: the installer loaded is not of sha256 %[1]s: run the line again" >&2; exit 1; }
  rm -f $B/bundle.sha256
  tar -xf $bundle -C $B
  echo %[1]s > $B/bundle.sha256
  rm -f $bundle
fi
echo "$(date +%%T) opening the code's tunnel"
W=$(mktemp -d)
trap 'ip link del rlark-join 2>/dev/null; rm -rf $W' EXIT
ip link del rlark-join 2>/dev/null || true
ip link add rlark-join type wireguard
cat > $W/wg.conf <<'RLARK_WG'
%[3]sRLARK_WG
wg setconf rlark-join $W/wg.conf
ip address add %[4]s dev rlark-join
ip link set rlark-join mtu %[5]d up
for prefix in %[6]s; do ip route replace $prefix dev rlark-join metric 49400; done
attempt=0
until curl --connect-timeout 5 -fsSk https://%[7]s/v1/bootstrap/ca -o $W/ca.crt; do
  attempt=$((attempt + 1))
  [ $attempt -lt 30 ] || { wg show rlark-join; echo "FAILED: Station API does not answer through the tunnel. Without a latest handshake above, UDP to the endpoints does not get out or the code has expired; with one, the hub does not relay" >&2; exit 1; }
  sleep 2
done
echo "%[8]s  $W/ca.crt" | sha256sum -c --status - || { echo "FAILED: this is not Station API's CA" >&2; exit 1; }
curl -fsS --cacert $W/ca.crt https://%[7]s/b/%[9]s -o $W/join.sh
sh $W/join.sh
`

// PublicJoinCommand is the one line for a machine that reaches Station API no other way: document is the code's
// tunnel as station-controller computed it, and privateKey its key. The line is the code's secret whole; nothing in
// it is of use once the code is redeemed and its machine a node, or has expired.
func PublicJoinCommand(document, privateKey string, installer Installer, stationAPI, code, caDigest string) (string, error) {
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
	script := fmt.Sprintf(publicJoinScript, installer.SHA256, installer.URL, config, tunnel.Address, tunnel.MTU, strings.Join(routes, " "), stationAPI, caDigest, code)
	return "echo " + base64.StdEncoding.EncodeToString([]byte(script)) + " | base64 -d | sudo sh", nil
}
