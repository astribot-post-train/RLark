package stationidentity

import (
	"context"
	"net"
	"net/http"
	"regexp"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
)

var (
	hardwareAddressPattern = regexp.MustCompile(`^[0-9a-f]{2}(:[0-9a-f]{2}){5}$`)
	hostKeyPattern         = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)
)

type discoveredRequest struct {
	documentRequest
	Hosts  []nodeapi.Host `json:"hosts"`
	ScanID string         `json:"scan_id,omitempty"`
	Final  bool           `json:"final,omitempty"`
	Failed bool           `json:"failed,omitempty"`
}

// ServeDiscovered takes what a hub of a site that declares discovery found on
// the site's network, for the hub's own identity, and keeps a Machine for
// every host whose key a NodeClass declares as its factory's. A host that
// shows the key its Machine is known by is that machine, wherever its lease
// has put it. It writes what was seen and where; what the machine is,
// station-controller reads.
func (d *NetworkDocuments) ServeDiscovered(w http.ResponseWriter, r *http.Request) {
	var request discoveredRequest
	if !decodeBody(w, r, &request) || !d.proven(w, request.documentRequest) {
		return
	}
	if len(request.Hosts) > nodeapi.MaxHosts {
		writeError(w, http.StatusBadRequest, "at most 256 hosts")
		return
	}
	// A scan that failed is said so once, at its end, with no hosts.
	failure := request.Final && len(request.Hosts) == 0
	if request.ScanID == "" || (request.Failed && !failure) {
		writeError(w, http.StatusBadRequest, "invalid discovery scan result")
		return
	}
	scan, err := d.pendingDiscoveryScan(r.Context(), request.PublicKey)
	if err != nil {
		unavailable(w, "discovery scan", err, "discovery scan storage unavailable")
		return
	}
	if scan == nil || scan.ID != request.ScanID {
		writeError(w, http.StatusConflict, "the discovery scan is no longer pending for this Hub")
		return
	}
	full, err := d.takeScanResult(r.Context(), scan, request)
	if err != nil {
		unavailable(w, "discovered machines", err, "machine storage unavailable")
		return
	}
	if full {
		writeError(w, http.StatusTooManyRequests, "the site has reached its unclassified Machine limit")
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"hosts": len(request.Hosts)})
}

// takeScanResult keeps the hosts of one part of the scan's result, within the time the scan has left, and ends the
// scan with its final part; full is that of discovered.
func (d *NetworkDocuments) takeScanResult(ctx context.Context, scan *pendingScan, result discoveredRequest) (full bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, scan.deadline().Sub(d.Now()))
	defer cancel()
	if !result.Failed {
		if full, err = d.discovered(ctx, result.Hosts, scan); err != nil {
			return false, err
		}
	}
	if result.Final {
		err = d.finishDiscoveryScan(ctx, scan, result.PublicKey, result.Failed || full)
	}
	return full, err
}

// discovered keeps a Machine for every host it may; full says some were left out because the site has as many
// unclassified Machines as it may.
func (d *NetworkDocuments) discovered(ctx context.Context, hosts []nodeapi.Host, scan *pendingScan) (full bool, err error) {
	index, err := d.discoveryIndex(ctx, scan)
	if err != nil {
		return false, err
	}
	machines, now := d.Client.Resource(MachineGVR).Namespace(identity.StationNamespace), d.Now()
	for _, host := range hosts {
		left, err := index.keep(ctx, machines, host, now)
		if err != nil {
			return false, err
		}
		full = full || left
	}
	return full, nil
}

// validHost says one reported host is well formed: an IPv4 address, an SSH host key fingerprint and, on the hub's
// own network, a unicast hardware address.
func validHost(host nodeapi.Host) bool {
	reachable := isIPv4(host.Address) && host.Port >= 1 && host.Port <= 65535
	ssh := hostKeyPattern.MatchString(host.HostKey) && len(host.HostKeyAlgorithm) <= 64 && len(host.Banner) <= 200
	if !reachable || !ssh || host.MAC == "" {
		return reachable && ssh
	}
	mac, err := net.ParseMAC(host.MAC)
	return err == nil && hardwareAddressPattern.MatchString(strings.ToLower(host.MAC)) && mac[0]&1 == 0
}

func isIPv4(address string) bool {
	return net.ParseIP(address).To4() != nil
}

func validDiscoverySSH(host nodeapi.Host) bool {
	switch host.HostKeyAlgorithm {
	case "ssh-ed25519", "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521", "ssh-rsa":
		return strings.HasPrefix(host.Banner, "SSH-") && !strings.ContainsAny(host.Banner, "\r\n")
	default:
		return false
	}
}
