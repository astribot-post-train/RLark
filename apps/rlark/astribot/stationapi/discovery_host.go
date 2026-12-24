package stationapi

import (
	"net"
	"regexp"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
)

var (
	// unicastMAC takes no group address: the lowest bit of the first byte marks one.
	unicastMAC     = regexp.MustCompile(`^[0-9a-fA-F][02468aceACE](:[0-9a-fA-F]{2}){5}$`)
	hostKeyPattern = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)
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
	return reachable && ssh && (host.MAC == "" || unicastMAC.MatchString(host.MAC))
}

func validDiscoverySSH(host nodeapi.Host) bool {
	switch host.HostKeyAlgorithm {
	case "ssh-ed25519", "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521", "ssh-rsa":
		return strings.HasPrefix(host.Banner, "SSH-") && !strings.ContainsAny(host.Banner, "\r\n")
	default:
		return false
	}
}
