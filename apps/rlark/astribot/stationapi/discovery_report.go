package stationapi

import (
	"context"
	"net/http"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
)

type discoveredRequest struct {
	documentRequest
	Hosts  []nodeapi.Host `json:"hosts"`
	ScanID string         `json:"scan_id,omitempty"`
	Final  bool           `json:"final,omitempty"`
	Failed bool           `json:"failed,omitempty"`
}

// ServeDiscovered takes what a hub of a site that declares discovery found on the site's network, for the hub's own
// identity, and keeps a Machine for every host it may. It writes what was seen and where; what the machine is,
// station-controller reads.
func (d *NetworkDocuments) ServeDiscovered(w http.ResponseWriter, r *http.Request) {
	var request discoveredRequest
	if !decodeBody(w, r, &request) || !d.proven(w, r, request.documentRequest) {
		return
	}
	if len(request.Hosts) > nodeapi.MaxHosts {
		writeError(w, r, http.StatusBadRequest, "at most 256 hosts")
		return
	}
	// A scan that failed is said so once, at its end, with no hosts.
	failure := request.Final && len(request.Hosts) == 0
	if request.ScanID == "" || (request.Failed && !failure) {
		writeError(w, r, http.StatusBadRequest, "invalid discovery scan result")
		return
	}
	scan, err := d.pendingDiscoveryScan(r.Context(), request.PublicKey)
	if err != nil {
		unavailable(w, r, "discovery scan", err, "discovery scan storage unavailable")
		return
	}
	if scan == nil || scan.ID != request.ScanID {
		writeError(w, r, http.StatusConflict, "the discovery scan is no longer pending for this Hub")
		return
	}
	full, err := d.takeScanResult(r.Context(), scan, request)
	if err != nil {
		unavailable(w, r, "discovered machines", err, "machine storage unavailable")
		return
	}
	if full {
		writeError(w, r, http.StatusTooManyRequests, "the site has reached its unclassified Machine limit")
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"hosts": len(request.Hosts)})
}

// takeScanResult keeps the hosts of one part of the scan's result, within the time the scan has left, and ends the
// scan with its final part; full says hosts were left out because the site has as many unclassified Machines as it may.
func (d *NetworkDocuments) takeScanResult(ctx context.Context, scan *pendingScan, result discoveredRequest) (full bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, scan.deadline().Sub(d.Now()))
	defer cancel()
	if !result.Failed {
		if full, err = d.keepHosts(ctx, result.Hosts, scan); err != nil {
			return false, err
		}
	}
	if result.Final {
		err = d.finishDiscoveryScan(ctx, scan, result.PublicKey, result.Failed || full)
	}
	return full, err
}

func (d *NetworkDocuments) keepHosts(ctx context.Context, hosts []nodeapi.Host, scan *pendingScan) (full bool, err error) {
	report, err := d.newDiscoveryReport(ctx, scan)
	if err != nil {
		return false, err
	}
	for _, host := range hosts {
		left, err := report.keep(ctx, host)
		if err != nil {
			return false, err
		}
		full = full || left
	}
	return full, nil
}
