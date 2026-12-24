package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/stationapi"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
)

type scanAttempt struct {
	id      string
	hosts   []nodeapi.Host
	scanErr error
}

// stationAPI posts a request to Station API.
type stationAPI func(path string, request stationapi.Request) (stationapi.Answer, error)

// run asks whether a scan is requested, and reports what the probe found for
// it. The result stays until none is requested: a report that failed is sent
// again without another probe.
func (attempt *scanAttempt) run(request stationAPI, probe func(context.Context) ([]nodeapi.Host, error)) error {
	answer, err := request("/v1/network/discovery-scan", &nodeapi.KeyProof{})
	if err != nil {
		return err
	}
	if answer.Status == http.StatusNoContent {
		*attempt = scanAttempt{}
		return nil
	}
	if answer.Status != http.StatusOK {
		return errors.New(answer.String() + " to the discovery scan check")
	}
	var scan nodeapi.DiscoveryScan
	if err := json.Unmarshal(answer.Body, &scan); err != nil {
		return fmt.Errorf("read discovery scan request: %w", err)
	}
	if !time.Now().Before(scan.Deadline) {
		return nil
	}
	if attempt.id != scan.ID {
		ctx, cancel := context.WithDeadline(context.Background(), scan.Deadline)
		hosts, err := probe(ctx)
		cancel()
		*attempt = scanAttempt{id: scan.ID, hosts: hosts, scanErr: err}
	}
	if attempt.scanErr != nil {
		return errors.Join(attempt.scanErr, request.reportFailure(scan.ID))
	}
	return request.reportHosts(scan.ID, attempt.hosts)
}

const reportPath = "/v1/network/discovered"

func (request stationAPI) reportFailure(scan string) error {
	answer, err := request(reportPath, &nodeapi.DiscoveryReport{ScanID: scan, Final: true, Failed: true})
	if err == nil && answer.Status != http.StatusOK && answer.Status != http.StatusConflict {
		err = errors.New(answer.String() + " to the discovery scan failure")
	}
	return err
}

// reportHosts sends what the scan found in parts of nodeapi.MaxHosts.
func (request stationAPI) reportHosts(scan string, found []nodeapi.Host) error {
	for start := 0; ; start += nodeapi.MaxHosts {
		end := min(start+nodeapi.MaxHosts, len(found))
		final := end == len(found)
		answer, err := request(reportPath, &nodeapi.DiscoveryReport{ScanID: scan, Hosts: found[start:end], Final: final})
		if err != nil || answer.Status == http.StatusConflict {
			return err
		}
		if answer.Status == http.StatusTooManyRequests && !final {
			return errors.Join(errors.New("Station API reached the discovery candidate limit"), request.reportFailure(scan))
		}
		if answer.Status != http.StatusOK {
			return errors.New(answer.String() + " to the discovery scan result")
		}
		if final {
			return nil
		}
	}
}
