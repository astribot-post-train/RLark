package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
)

type discoveryAttempt struct {
	id      string
	hosts   []nodeapi.Host
	scanErr error
}

type discoveryAPI func(path string, request provable) (int, []byte, error)

func (attempt *discoveryAttempt) poll(declared *discovery, api *stationClient) error {
	url, ca, err := stationAPIOf(api.directory)
	// A Hub whose tunnel a pod runs uses the address and CA mounted in its pod.
	if errors.Is(err, errNoStationAPI) && os.Getenv("STATION_API_URL") != "" {
		url = os.Getenv("STATION_API_URL")
		ca, err = os.ReadFile(os.Getenv("STATION_API_CA_FILE"))
	}
	if err != nil {
		return err
	}
	return attempt.run(func(path string, request provable) (int, []byte, error) {
		return api.post(url, ca, path, request)
	}, func(ctx context.Context) ([]nodeapi.Host, error) {
		return declared.scan(ctx, attached(), neighbour, ownAddresses()...)
	})
}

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
	if scan.ID == "" || !time.Now().Before(scan.Deadline) {
		return nil
	}
	if attempt.id != scan.ID {
		ctx, cancel := context.WithDeadline(context.Background(), scan.Deadline)
		hosts, err := probe(ctx)
		cancel()
		*attempt = discoveryAttempt{id: scan.ID, hosts: hosts, scanErr: err}
	}
	if attempt.scanErr != nil {
		status, _, err := request("/v1/network/discovered", &nodeapi.DiscoveryReport{ScanID: scan.ID, Final: true, Failed: true})
		if err == nil && status != http.StatusOK && status != http.StatusConflict {
			err = fmt.Errorf("Station API answered %d to the discovery scan failure", status)
		}
		return errors.Join(attempt.scanErr, err)
	}
	return reportDiscoveryScan(scan, attempt.hosts, func(report *nodeapi.DiscoveryReport) (int, error) {
		status, _, err := request("/v1/network/discovered", report)
		return status, err
	})
}

func reportDiscoveryScan(scan nodeapi.DiscoveryScan, found []nodeapi.Host, send func(*nodeapi.DiscoveryReport) (int, error)) error {
	for start := 0; ; start += nodeapi.MaxHosts {
		end := min(start+nodeapi.MaxHosts, len(found))
		final := end == len(found)
		status, err := send(&nodeapi.DiscoveryReport{ScanID: scan.ID, Hosts: found[start:end], Final: final})
		if err != nil || status == http.StatusConflict {
			return err
		}
		if status == http.StatusTooManyRequests && !final {
			_, err := send(&nodeapi.DiscoveryReport{ScanID: scan.ID, Final: true, Failed: true})
			return errors.Join(fmt.Errorf("Station API reached the discovery candidate limit"), err)
		}
		if status != http.StatusOK {
			return fmt.Errorf("Station API answered %d to the discovery scan result", status)
		}
		if final {
			return nil
		}
	}
}
