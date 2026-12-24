package stationapi

import (
	"net"
	"regexp"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
)

var (
	hardwareAddressPattern = regexp.MustCompile(`^[0-9a-f]{2}(:[0-9a-f]{2}){5}$`)
	hostKeyPattern         = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)
)

// discoveredHost is a valid host of a hub's report with the NodeClass whose factory host key it shows, "" for none.
type discoveredHost struct {
	nodeapi.Host
	ip    net.IP
	class string
}

// validHost says one reported host is well formed: an IPv4 address, an SSH host key fingerprint and, on the hub's
// own network, a unicast hardware address.
func validHost(host nodeapi.Host) bool {
	reachable := stationidentity.IsIPv4(host.Address) && host.Port >= 1 && host.Port <= 65535
	ssh := hostKeyPattern.MatchString(host.HostKey) && len(host.HostKeyAlgorithm) <= 64 && len(host.Banner) <= 200
	if !reachable || !ssh || host.MAC == "" {
		return reachable && ssh
	}
	mac, err := net.ParseMAC(host.MAC)
	return err == nil && hardwareAddressPattern.MatchString(strings.ToLower(host.MAC)) && mac[0]&1 == 0
}

func validDiscoverySSH(host nodeapi.Host) bool {
	switch host.HostKeyAlgorithm {
	case "ssh-ed25519", "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521", "ssh-rsa":
		return strings.HasPrefix(host.Banner, "SSH-") && !strings.ContainsAny(host.Banner, "\r\n")
	default:
		return false
	}
}
