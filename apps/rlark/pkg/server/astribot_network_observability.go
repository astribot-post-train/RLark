package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

func decodeNetworkRequest(c *gin.Context, dst any, limit int64) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(dst)
	if err == nil {
		err = decoder.Decode(new(any))
		if err == io.EOF {
			return true
		}
	}
	var oversized *http.MaxBytesError
	if errors.As(err, &oversized) {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "network telemetry request exceeds size limit"})
	} else {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid network telemetry request"})
	}
	return false
}

// handleNetworkBatch stores the windows of a node's batch whose destinations are registered and names the others.
func (s *Server) handleNetworkBatch(c *gin.Context) {
	batch, certified := readNetworkBatch(c)
	if !certified {
		return
	}
	now := time.Now().UTC()
	if err := batch.Validate(now); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	registrations := s.authorizeNetworkBatch(c, batch)
	if registrations == nil {
		return
	}
	accepted, receipt := splitWindows(batch, registrations)
	if len(accepted.Windows) > 0 && !s.storeNetworkBatch(c, accepted, now) {
		return
	}
	if len(receipt.RejectedWindows) > 0 {
		c.JSON(http.StatusOK, receipt)
		return
	}
	c.Status(http.StatusNoContent)
}

// readNetworkBatch reads the batch of the node the request's telemetry certificate names; if it is not certified, the
// request has been answered.
func readNetworkBatch(c *gin.Context) (batch observability.Batch, certified bool) {
	meta := GetCertMetaFromContext(c)
	if meta[apis.MetaCertRole] != observability.CertificateRole {
		c.JSON(http.StatusForbidden, gin.H{"error": "node telemetry certificate required"})
		return batch, false
	}
	if !decodeNetworkRequest(c, &batch, observability.MaxBatchBytes) {
		return batch, false
	}
	if batch.Source != observability.CertifiedNode(meta) {
		c.JSON(http.StatusForbidden, gin.H{"error": "source does not match certificate"})
		return batch, false
	}
	return batch, true
}

// authorizeNetworkBatch returns the registrations of the batch's nodes, its source among them as the instance its
// certificate was issued to; nil when the request has been answered.
func (s *Server) authorizeNetworkBatch(c *gin.Context, batch observability.Batch) map[observability.NodeRef]networkClusterRegistration {
	refs := map[observability.NodeRef]struct{}{batch.Source: {}}
	for _, window := range batch.Windows {
		refs[window.Destination] = struct{}{}
	}
	registrations := s.authorizeNetworkNodes(c, refs)
	if registrations == nil {
		return nil
	}
	source, exists := registrations[batch.Source]
	if !exists || source.uid != GetCertMetaFromContext(c)[observability.CertMetaClusterUID] {
		c.JSON(http.StatusForbidden, gin.H{"error": "source instance does not match certificate or registration"})
		return nil
	}
	return registrations
}

// splitWindows returns batch with only the windows whose destination is registered in the namespace they name, and the
// receipt that rejects the others.
func splitWindows(batch observability.Batch, registrations map[observability.NodeRef]networkClusterRegistration) (observability.Batch, observability.BatchReceipt) {
	accepted, receipt := batch, observability.BatchReceipt{}
	accepted.Windows = make([]observability.Window, 0, len(batch.Windows))
	for index, window := range batch.Windows {
		registration, exists := registrations[window.Destination]
		if exists && registration.namespace == window.DestinationNamespace {
			accepted.Windows = append(accepted.Windows, window)
		} else {
			receipt.RejectedWindows = append(receipt.RejectedWindows, observability.RejectedWindow{
				Index: index, Reason: observability.DestinationUnregistered,
			})
		}
	}
	return accepted, receipt
}

// storeNetworkBatch reports whether the batch was stored; if not, the request has been answered.
func (s *Server) storeNetworkBatch(c *gin.Context, batch observability.Batch, now time.Time) bool {
	err := s.dbClient.InsertNetworkBatch(c.Request.Context(), batch, now)
	switch {
	case err == nil:
		return true
	case errors.Is(err, db.ErrNetworkWindowQuota):
		c.Header("Retry-After", "30")
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "network telemetry source quota exceeded"})
	default:
		log.FromContext(c.Request.Context()).Error(err, "Network telemetry batch write failed")
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "telemetry storage unavailable"})
	}
	return false
}

// Cleanup continues after an operator switches the preview off.
func (s *Server) cleanupNetworkWindows(ctx context.Context) {
	logger := log.FromContext(ctx)
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-timer.C:
			queryCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := s.dbClient.DeleteExpiredNetworkWindows(queryCtx, now.Add(-observability.Retention-2*db.NetworkSnapshotLifetime))
			err = errors.Join(err, s.dbClient.DeleteExpiredNetworkSnapshots(queryCtx, now))
			cancel()
			if err != nil && ctx.Err() == nil {
				logger.Error(err, "Network telemetry retention cleanup failed")
			}
			timer.Reset(time.Minute)
		}
	}
}
