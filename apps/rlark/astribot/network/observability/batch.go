// Package observability defines closed telemetry windows shared by the node
// Agent and control plane.
package observability

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	BatchVersion            = "network-observability/v1alpha1"
	BatchPath               = "network-telemetry/v1alpha1/batches" // under the Server's /api group
	CertificateRole         = "network-telemetry"
	CertMetaCluster         = "network-cluster"
	CertMetaClusterUID      = "network-cluster-uid"
	CertMetaNode            = "network-node"
	CertMetaNodeUID         = "network-node-uid"
	MaxBatchBytes           = 256 << 10
	MaxWindowsPerBatch      = 128
	MaxDestinationsPerBatch = 16
	Retention               = 15 * time.Minute
)

type NodeRef struct {
	ClusterID string `json:"clusterId"`
	Name      string `json:"name"`
	UID       string `json:"uid"`
}

func (n NodeRef) Valid() bool {
	return n.UID != "" && len(n.UID) <= 64 &&
		len(validation.IsDNS1123Subdomain(n.ClusterID)) == 0 &&
		len(validation.IsDNS1123Subdomain(n.Name)) == 0
}

type Transport string

const (
	DirectTCP Transport = "direct_tcp"
	SSHRelay  Transport = "ssh_relay"
)

type BusinessWindow struct {
	UpBytes   int64 `json:"upBytes"`
	DownBytes int64 `json:"downBytes"`
}

type ProbeWindow struct {
	Outcomes            []ProbeOutcome `json:"outcomes,omitempty"`
	TimeoutCount        int            `json:"timeoutCount"`
	RTTMicroseconds     []int64        `json:"rttMicroseconds"`
	ConnectMicroseconds []int64        `json:"connectMicroseconds,omitempty"`
}

type Window struct {
	Sequence             int64           `json:"sequence"`
	Destination          NodeRef         `json:"destination"`
	DestinationNamespace string          `json:"destinationNamespace,omitempty"`
	Transport            Transport       `json:"transport"`
	RouteID              string          `json:"routeId"`
	Start                time.Time       `json:"start"`
	End                  time.Time       `json:"end"`
	BusinessConfigured   bool            `json:"businessConfigured,omitempty"`
	Business             *BusinessWindow `json:"business"`
	ProbeConfigured      bool            `json:"probeConfigured,omitempty"`
	Probe                *ProbeWindow    `json:"probe"`
}

type Batch struct {
	Version string   `json:"version"`
	Source  NodeRef  `json:"source"`
	Epoch   string   `json:"epoch"`
	Windows []Window `json:"windows"`
}

// BatchReceipt acknowledges committed windows and identifies any windows
// rejected for a permanent destination registration mismatch.
type BatchReceipt struct {
	RejectedWindows []RejectedWindow `json:"rejectedWindows"`
}

type RejectedWindow struct {
	Index  int    `json:"index"`
	Reason string `json:"reason"`
}

const DestinationUnregistered = "destination_unregistered"

var ErrBatchRejected = errors.New("network telemetry windows permanently rejected")

func (r BatchReceipt) Validate(windowCount int) error {
	if len(r.RejectedWindows) == 0 || len(r.RejectedWindows) > windowCount {
		return fmt.Errorf("invalid rejected window count")
	}
	lastIndex := -1
	for _, result := range r.RejectedWindows {
		if result.Index <= lastIndex || result.Index >= windowCount || result.Reason != DestinationUnregistered {
			return fmt.Errorf("invalid rejected window")
		}
		lastIndex = result.Index
	}
	return nil
}

func (b Batch) Validate(now time.Time) error {
	epoch, err := uuid.Parse(b.Epoch)
	if b.Version != BatchVersion || err != nil || b.Epoch != epoch.String() || epoch == uuid.Nil || !b.Source.Valid() {
		return fmt.Errorf("invalid version, source or process epoch")
	}
	if len(b.Windows) == 0 || len(b.Windows) > MaxWindowsPerBatch {
		return fmt.Errorf("invalid batch size")
	}
	type windowKey struct {
		DestinationUID string
		Transport      Transport
		RouteID        string
		Sequence       int64
	}
	keys := make(map[windowKey]struct{}, len(b.Windows))
	destinations := make(map[NodeRef]struct{})
	for i, window := range b.Windows {
		if err := window.validate(b.Source, now); err != nil {
			return fmt.Errorf("window %d: %w", i, err)
		}
		key := windowKey{window.Destination.UID, window.Transport, window.RouteID, window.Sequence}
		if _, exists := keys[key]; exists {
			return fmt.Errorf("window %d: duplicate path sequence", i)
		}
		keys[key] = struct{}{}
		destinations[window.Destination] = struct{}{}
	}
	if len(destinations) > MaxDestinationsPerBatch {
		return fmt.Errorf("too many batch destinations")
	}
	return nil
}

func (w Window) validate(source NodeRef, now time.Time) error {
	sameCluster := source.ClusterID == w.Destination.ClusterID
	if w.Sequence <= 0 || !w.Destination.Valid() || w.Destination == source ||
		w.RouteID == "" || len(w.RouteID) > 128 {
		return fmt.Errorf("invalid sequence or path")
	}
	if w.DestinationNamespace != "" && len(validation.IsDNS1123Label(w.DestinationNamespace)) != 0 {
		return fmt.Errorf("invalid destination namespace")
	}
	if (w.Transport != DirectTCP && w.Transport != SSHRelay) || (w.Transport == DirectTCP && !sameCluster) {
		return fmt.Errorf("invalid transport for path")
	}
	if duration := w.End.Sub(w.Start); duration <= 0 || duration > time.Minute ||
		w.End.Before(now.Add(-Retention)) || w.End.After(now.Add(5*time.Second)) {
		return fmt.Errorf("invalid window bounds")
	}
	if w.Business == nil && w.Probe == nil && !w.BusinessConfigured && !w.ProbeConfigured {
		return fmt.Errorf("no observations")
	}
	if w.Business != nil && (w.Business.UpBytes < 0 || w.Business.DownBytes < 0) {
		return fmt.Errorf("invalid byte count")
	}
	if w.Probe != nil {
		p := w.Probe
		if p.TimeoutCount < 0 || p.TimeoutCount > 128 || len(p.RTTMicroseconds) > 128-p.TimeoutCount ||
			(p.TimeoutCount+len(p.RTTMicroseconds) == 0 && len(p.Outcomes) == 0) || len(p.Outcomes) > 128 {
			return fmt.Errorf("invalid settled probe count")
		}
		if len(p.Outcomes) > 0 {
			var success, timeouts int
			for _, outcome := range p.Outcomes {
				switch outcome {
				case ProbeSucceeded:
					success++
				case ProbeTimedOut:
					timeouts++
				case ProbeRouteMismatch, ProbeBusy, ProbeFailed, ProbeDialFailed, ProbeDisconnected, ProbeUnconfirmed, ProbeTargetUnavailable:
				default:
					return fmt.Errorf("invalid probe outcome")
				}
			}
			if success != len(p.RTTMicroseconds) || timeouts != p.TimeoutCount {
				return fmt.Errorf("probe outcomes do not match settled counts")
			}
		}
		for _, rtt := range p.RTTMicroseconds {
			if rtt < 0 || rtt > int64((30*time.Second)/time.Microsecond) {
				return fmt.Errorf("invalid probe RTT")
			}
		}
		if len(p.ConnectMicroseconds) != 0 && len(p.ConnectMicroseconds) != len(p.RTTMicroseconds) {
			return fmt.Errorf("probe connect times do not match successes")
		}
		for _, elapsed := range p.ConnectMicroseconds {
			if elapsed < 0 || elapsed > (30*time.Second).Microseconds() {
				return fmt.Errorf("invalid probe connect time")
			}
		}
	}
	return nil
}
