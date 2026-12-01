package observability

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/google/uuid"
)

const businessWindowInterval = 10 * time.Second

// Route identifies the logical data path selected by the source NodeServer.
type Route struct {
	Namespace string
	Node      string
	Transport Transport
	ID        string
}

// SSHRouteID identifies the configured relay endpoint without publishing its address.
func SSHRouteID(address string) string {
	sum := sha256.Sum256([]byte(address))
	return "ssh-" + hex.EncodeToString(sum[:16])
}

type businessPath struct {
	destination     NodeRef
	bytes           BusinessWindow
	probeConfigured bool
	probe           ProbeWindow
}

// BusinessCollector closes bounded windows for configured logical paths.
// All writes and window rotations share one lock to keep bytes in one window.
type BusinessCollector struct {
	mu       sync.Mutex
	source   NodeRef
	epoch    string
	sequence int64
	start    time.Time
	paths    map[Route]*businessPath
}

func NewBusinessCollector(source NodeRef, routes map[Route]NodeRef, start time.Time) *BusinessCollector {
	paths := make(map[Route]*businessPath, len(routes))
	for route, destination := range routes {
		paths[route] = &businessPath{destination: destination}
	}
	return &BusinessCollector{source: source, epoch: uuid.NewString(), start: start, paths: paths}
}

// Observer returns a write callback for a configured route.
func (c *BusinessCollector) Observer(route Route) func(bool, int) {
	path, ok := c.paths[route]
	if !ok {
		return nil
	}
	return func(up bool, bytes int) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if up {
			path.bytes.UpBytes += int64(bytes)
		} else {
			path.bytes.DownBytes += int64(bytes)
		}
	}
}

// RunProbe schedules an explicitly configured path. Resolution failures do not
// generate a settled observation; a dial with no valid reply records a miss.
func (c *BusinessCollector) RunProbe(ctx context.Context, route Route, probe func(context.Context) (time.Duration, bool)) {
	path := c.paths[route]
	timer := time.NewTimer(2*time.Second + rand.N(2*time.Second))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			start := time.Now()
			rtt, attempted := probe(ctx)
			if attempted && ctx.Err() == nil {
				c.mu.Lock()
				if rtt > 0 {
					path.probe.RTTMicroseconds = append(path.probe.RTTMicroseconds, rtt.Microseconds())
				} else {
					path.probe.TimeoutCount++
				}
				c.mu.Unlock()
			}
			timer.Reset(max(0, 10*time.Second-time.Since(start)) + rand.N(time.Second))
		}
	}
}

func (c *BusinessCollector) ConfigureProbe(route Route) {
	c.paths[route].probeConfigured = true
}

func (c *BusinessCollector) closeWindow(now time.Time) Batch {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sequence++
	batch := Batch{Version: BatchVersion, Source: c.source, Epoch: c.epoch}
	for route, path := range c.paths {
		if duration := now.Sub(c.start); duration > 0 && duration <= time.Minute {
			observed := path.bytes
			var probe *ProbeWindow
			if path.probe.TimeoutCount > 0 || len(path.probe.RTTMicroseconds) > 0 {
				settled := path.probe
				probe = &settled
			}
			batch.Windows = append(batch.Windows, Window{
				Sequence: c.sequence, Destination: path.destination, DestinationNamespace: route.Namespace, RouteID: route.ID,
				Transport: route.Transport, Start: c.start.UTC(), End: now.UTC(), Business: &observed,
				ProbeConfigured: path.probeConfigured, Probe: probe,
			})
		}
		path.bytes = BusinessWindow{}
		path.probe = ProbeWindow{}
	}
	c.start = now
	return batch
}

// Run rotates windows independently of forwarding and keeps the last six
// unsent batches. Retries send the original epoch, sequence and byte counts.
func (c *BusinessCollector) Run(ctx context.Context, send func(context.Context, Batch) (time.Duration, error), onError func(error), onDrop func()) {
	const maxPending = 6
	ticker := time.NewTimer(businessWindowInterval + rand.N(500*time.Millisecond))
	defer ticker.Stop()
	retry := time.NewTicker(2 * time.Second)
	defer retry.Stop()
	pending := make([]Batch, 0, maxPending)
	var retryAt time.Time
	backoff := 2 * time.Second
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			ticker.Reset(businessWindowInterval)
			batch := c.closeWindow(time.Now())
			if len(batch.Windows) == 0 {
				continue
			}
			if len(pending) == maxPending {
				pending[0] = Batch{}
				pending = pending[1:]
				onDrop()
			}
			pending = append(pending, batch)
		case now := <-retry.C:
			if len(pending) == 0 || now.Before(retryAt) {
				continue
			}
			retryAfter, err := send(ctx, pending[0])
			if err != nil {
				if ctx.Err() == nil {
					onError(err)
				}
				if !errors.Is(err, ErrBatchRejected) {
					retryAt = time.Now().Add(max(backoff, retryAfter) + rand.N(500*time.Millisecond))
					backoff = min(backoff*2, 30*time.Second)
					continue
				}
			}
			backoff = 2 * time.Second
			pending[0] = Batch{}
			pending = pending[1:]
		}
	}
}
