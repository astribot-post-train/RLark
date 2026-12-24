package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
)

type discoveryAttempt struct {
	id      string
	hosts   []nodeapi.Host
	scanErr error
}

// discoveryAPI posts a request to Station API and returns the status and body of the answer.
type discoveryAPI func(path string, request provable) (int, []byte, error)

// run asks whether a scan is requested, and reports what the probe found for
// it. The result stays until none is requested: a report that failed is sent
// again without another probe.
func (attempt *discoveryAttempt) run(request discoveryAPI, probe func(context.Context) ([]nodeapi.Host, error)) error {
	status, body, err := request("/v1/network/discovery-scan", &nodeapi.KeyProof{})
	if err != nil {
		return err
	}
	if status == http.StatusNoContent {
		*attempt = discoveryAttempt{}
		return nil
	}
	if status != http.StatusOK {
		return fmt.Errorf("Station API answered %d to the discovery scan check", status)
	}
	var scan nodeapi.DiscoveryScan
	if err := json.Unmarshal(body, &scan); err != nil {
		return fmt.Errorf("read discovery scan request: %w", err)
	}
	if !time.Now().Before(scan.Deadline) {
		return nil
	}
	if attempt.id != scan.ID {
		ctx, cancel := context.WithDeadline(context.Background(), scan.Deadline)
		hosts, err := probe(ctx)
		cancel()
		*attempt = discoveryAttempt{id: scan.ID, hosts: hosts, scanErr: err}
	}
	if attempt.scanErr != nil {
		return errors.Join(attempt.scanErr, request.reportFailure(scan.ID))
	}
	return request.reportHosts(scan.ID, attempt.hosts)
}

func (request discoveryAPI) report(report *nodeapi.DiscoveryReport) (int, error) {
	status, _, err := request("/v1/network/discovered", report)
	return status, err
}

func (request discoveryAPI) reportFailure(scan string) error {
	status, err := request.report(&nodeapi.DiscoveryReport{ScanID: scan, Final: true, Failed: true})
	if err == nil && status != http.StatusOK && status != http.StatusConflict {
		err = fmt.Errorf("Station API answered %d to the discovery scan failure", status)
	}
	return err
}

// reportHosts sends what the scan found in parts of nodeapi.MaxHosts.
func (request discoveryAPI) reportHosts(scan string, found []nodeapi.Host) error {
	for start := 0; ; start += nodeapi.MaxHosts {
		end := min(start+nodeapi.MaxHosts, len(found))
		final := end == len(found)
		status, err := request.report(&nodeapi.DiscoveryReport{ScanID: scan, Hosts: found[start:end], Final: final})
		if err != nil || status == http.StatusConflict {
			return err
		}
		if status == http.StatusTooManyRequests && !final {
			return errors.Join(errors.New("Station API reached the discovery candidate limit"), request.reportFailure(scan))
		}
		if status != http.StatusOK {
			return fmt.Errorf("Station API answered %d to the discovery scan result", status)
		}
		if final {
			return nil
		}
	}
}
