// Package observability defines closed telemetry windows shared by the node
// Agent and control plane.
package observability

import (
	"errors"
	"fmt"
	"slices"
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

	maxRouteIDLength  = 128
	maxWindowDuration = time.Minute
	maxClockSkew      = 5 * time.Second
	maxProbeSamples   = 128 // in one window
	maxProbeTime      = 30 * time.Second
)

type NodeRef struct {
	ClusterID string `json:"clusterId"`
	Name      string `json:"name"`
	UID       string `json:"uid"`
}

// CertifiedNode is the node a telemetry certificate's metadata names.
func CertifiedNode(meta map[string]string) NodeRef {
	return NodeRef{ClusterID: meta[CertMetaCluster], Name: meta[CertMetaNode], UID: meta[CertMetaNodeUID]}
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

// ProbeWindow has an outcome per probe, a count of the timeouts among them, and
// both times of each success.
type ProbeWindow struct {
	Outcomes            []ProbeOutcome `json:"outcomes,omitempty"`
	TimeoutCount        int            `json:"timeoutCount"`
	RTTMicroseconds     []int64        `json:"rttMicroseconds"`
	ConnectMicroseconds []int64        `json:"connectMicroseconds,omitempty"`
}

type Window struct {
	Sequence             int64           `json:"sequence"`
	Destination          NodeRef         `json:"destination"`
	DestinationNamespace string          `json:"destinationNamespace"`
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

func (b Batch) Validate(now time.Time) error {
	epoch, err := uuid.Parse(b.Epoch)
	canonicalEpoch := err == nil && epoch != uuid.Nil && b.Epoch == epoch.String()
	if b.Version != BatchVersion || !canonicalEpoch || !b.Source.Valid() {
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
	toOther := w.Destination.Valid() && w.Destination != source
	routed := w.RouteID != "" && len(w.RouteID) <= maxRouteIDLength
	if w.Sequence <= 0 || !toOther || !routed {
		return fmt.Errorf("invalid sequence or path")
	}
	if len(validation.IsDNS1123Label(w.DestinationNamespace)) != 0 {
		return fmt.Errorf("invalid destination namespace")
	}
	directInCluster := w.Transport == DirectTCP && source.ClusterID == w.Destination.ClusterID
	if !directInCluster && w.Transport != SSHRelay {
		return fmt.Errorf("invalid transport for path")
	}
	duration := w.End.Sub(w.Start)
	expired, ahead := w.End.Before(now.Add(-Retention)), w.End.After(now.Add(maxClockSkew))
	if duration <= 0 || duration > maxWindowDuration || expired || ahead {
		return fmt.Errorf("invalid window bounds")
	}
	observesBusiness := w.Business != nil || w.BusinessConfigured
	observesProbe := w.Probe != nil || w.ProbeConfigured
	if !observesBusiness && !observesProbe {
		return fmt.Errorf("no observations")
	}
	if w.Business != nil && (w.Business.UpBytes < 0 || w.Business.DownBytes < 0) {
		return fmt.Errorf("invalid byte count")
	}
	if w.Probe != nil {
		return w.Probe.validate()
	}
	return nil
}

func (p ProbeWindow) validate() error {
	if len(p.Outcomes) == 0 || len(p.Outcomes) > maxProbeSamples {
		return fmt.Errorf("invalid probe count")
	}
	if err := p.validateOutcomes(); err != nil {
		return err
	}
	if slices.ContainsFunc(p.RTTMicroseconds, invalidProbeTime) {
		return fmt.Errorf("invalid probe RTT")
	}
	if len(p.ConnectMicroseconds) != len(p.RTTMicroseconds) {
		return fmt.Errorf("probe connect times do not match successes")
	}
	if slices.ContainsFunc(p.ConnectMicroseconds, invalidProbeTime) {
		return fmt.Errorf("invalid probe connect time")
	}
	return nil
}

func (p ProbeWindow) validateOutcomes() error {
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
	return nil
}

func invalidProbeTime(microseconds int64) bool {
	return microseconds < 0 || microseconds > maxProbeTime.Microseconds()
}
