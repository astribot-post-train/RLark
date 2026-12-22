package server

import (
	"context"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"math/big"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"golang.org/x/time/rate"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

type networkAdmission struct {
	global  *rate.Limiter
	sources [256]*rate.Limiter
	active  chan struct{}
}

func newNetworkAdmission() *networkAdmission {
	a := &networkAdmission{global: rate.NewLimiter(24, 8), active: make(chan struct{}, 4)}
	for i := range a.sources {
		a.sources[i] = rate.NewLimiter(2, 4)
	}
	return a
}

func (a *networkAdmission) acquire(uid string) bool {
	select {
	case a.active <- struct{}{}:
	default:
		return false
	}
	key := fnv.New32a()
	_, _ = key.Write([]byte(uid))
	if a.sources[key.Sum32()%uint32(len(a.sources))].Allow() && a.global.Allow() {
		return true
	}
	<-a.active
	return false
}

// admitNetworkTelemetry holds a telemetry certificate to its one route and takes a slot and a deadline for its request;
// every other certificate passes. It runs before the revocation check, so it also limits the database reads of that
// check. A request that is not admitted has been answered.
func (s *Server) admitNetworkTelemetry(ctx *gin.Context, meta map[string]string) (release func(), admitted bool) {
	if meta[apis.MetaCertRole] != observability.CertificateRole {
		return func() {}, true
	}
	if ctx.FullPath() != "/api/"+observability.BatchPath || ctx.Request.Method != http.MethodPost {
		ctx.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "node telemetry certificate is scoped to telemetry intake"})
		return nil, false
	}
	if !s.networkAdmission.acquire(meta[observability.CertMetaNodeUID]) {
		ctx.Header("Retry-After", "1")
		ctx.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"error": "network telemetry intake is busy"})
		return nil, false
	}
	requestCtx, cancel := context.WithTimeout(ctx.Request.Context(), 10*time.Second)
	ctx.Request = ctx.Request.WithContext(requestCtx)
	return func() {
		cancel()
		<-s.networkAdmission.active
	}, true
}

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

type networkClusterRegistration struct {
	namespace string
	uid       string
}

func (s *Server) networkRegistrations(ctx context.Context) (map[string]networkClusterRegistration, error) {
	clusters, err := s.rlarkClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, fmt.Errorf("list network telemetry clusters: %w", err)
	}
	registrations := make(map[string]networkClusterRegistration, len(clusters.Items))
	claims := make(map[string]int, len(clusters.Items))
	for _, cluster := range clusters.Items {
		if !cluster.DeletionTimestamp.IsZero() {
			continue
		}
		claims[cluster.Spec.AgentNamespace]++
		if !cluster.Spec.Delisted && cluster.Spec.AgentNamespace != "" {
			registrations[cluster.Name] = networkClusterRegistration{cluster.Spec.AgentNamespace, string(cluster.UID)}
		}
	}
	for id, registration := range registrations {
		if claims[registration.namespace] != 1 {
			delete(registrations, id)
		}
	}
	return registrations, nil
}

// A missing or replaced instance is a permanent rejection for that reference.
func (s *Server) verifyNetworkNodes(ctx context.Context, refs map[observability.NodeRef]struct{}) (map[observability.NodeRef]networkClusterRegistration, error) {
	registrations, err := s.networkRegistrations(ctx)
	if err != nil {
		return nil, err
	}
	valid := make(map[observability.NodeRef]networkClusterRegistration, len(refs))
	client := s.rlarkClient.RlinfV1alpha1()
	for ref := range refs {
		registration, exists := registrations[ref.ClusterID]
		if !exists {
			continue
		}
		node, err := client.Nodes(registration.namespace).Get(ctx, ref.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read network telemetry node: %w", err)
		}
		if string(node.UID) == ref.UID && node.DeletionTimestamp.IsZero() {
			valid[ref] = registration
		}
	}
	return valid, nil
}

func (s *Server) authorizeNetworkNodes(c *gin.Context, refs map[observability.NodeRef]struct{}) map[observability.NodeRef]networkClusterRegistration {
	nodes, err := s.verifyNetworkNodes(c.Request.Context(), refs)
	if err != nil {
		log.FromContext(c.Request.Context()).Error(err, "Network telemetry registration lookup failed")
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "node registration unavailable"})
		return nil
	}
	return nodes
}

func (s *Server) handleIssueNetworkCertificate(c *gin.Context) {
	if !auth.PermissionChecker.IsAdmin(GetCertMetaFromContext(c)) {
		c.JSON(http.StatusForbidden, gin.H{"error": "admin permission required"})
		return
	}
	var request struct {
		Node observability.NodeRef `json:"node"`
		CSR  string                `json:"csrPem"`
	}
	if !decodeNetworkRequest(c, &request, 16<<10) {
		return
	}
	block, rest := pem.Decode([]byte(request.CSR))
	if !request.Node.Valid() || block == nil || block.Type != "CERTIFICATE REQUEST" || len(rest) != 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "valid node and PEM certificate request required"})
		return
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil || csr.CheckSignature() != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid certificate request signature"})
		return
	}
	registrations := s.authorizeNetworkNodes(c, map[observability.NodeRef]struct{}{request.Node: {}})
	if registrations == nil {
		return
	}
	registration, exists := registrations[request.Node]
	if !exists {
		c.JSON(http.StatusForbidden, gin.H{"error": "node instance is not registered"})
		return
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "certificate signing unavailable"})
		return
	}
	now := time.Now().UTC()
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: observability.CertificateRole},
		NotBefore:    now.Add(-time.Minute), NotAfter: now.Add(24 * time.Hour),
		PublicKey:             csr.PublicKey,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		SubjectKeyId:          []byte(uuid.NewString()),
		BasicConstraintsValid: true,
	}
	cert.SetX509CertMeta(template, map[string]string{
		apis.MetaCertRole:                observability.CertificateRole,
		observability.CertMetaCluster:    request.Node.ClusterID,
		observability.CertMetaClusterUID: registration.uid,
		observability.CertMetaNode:       request.Node.Name,
		observability.CertMetaNodeUID:    request.Node.UID,
	})
	certificate, err := s.ca[0].SignX509Certificate(template)
	if err != nil {
		log.FromContext(c.Request.Context()).Error(err, "Network telemetry certificate signing failed")
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "certificate signing unavailable"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusCreated, gin.H{
		"certPem": string(certificate), "expiresAt": template.NotAfter,
		"serialNumber": serial.String(), "subjectKeyId": fmt.Sprintf("%x", template.SubjectKeyId),
	})
}

func (s *Server) handleNetworkBatch(c *gin.Context) {
	meta := GetCertMetaFromContext(c)
	if meta[apis.MetaCertRole] != observability.CertificateRole {
		c.JSON(http.StatusForbidden, gin.H{"error": "node telemetry certificate required"})
		return
	}
	if deadline, ok := c.Request.Context().Deadline(); ok {
		writer := http.NewResponseController(c.Writer)
		if writer.SetReadDeadline(deadline) == nil {
			defer func() { _ = writer.SetReadDeadline(time.Time{}) }()
		}
	}
	var batch observability.Batch
	if !decodeNetworkRequest(c, &batch, observability.MaxBatchBytes) {
		return
	}
	source := observability.NodeRef{ClusterID: meta[observability.CertMetaCluster], Name: meta[observability.CertMetaNode], UID: meta[observability.CertMetaNodeUID]}
	if batch.Source != source {
		c.JSON(http.StatusForbidden, gin.H{"error": "source does not match certificate"})
		return
	}
	now := time.Now().UTC()
	if err := batch.Validate(now); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	refs := map[observability.NodeRef]struct{}{source: {}}
	for _, window := range batch.Windows {
		refs[window.Destination] = struct{}{}
	}
	registrations := s.authorizeNetworkNodes(c, refs)
	if registrations == nil {
		return
	}
	if registration, exists := registrations[source]; !exists || registration.uid != meta[observability.CertMetaClusterUID] {
		c.JSON(http.StatusForbidden, gin.H{"error": "source instance does not match certificate or registration"})
		return
	}

	accepted := batch
	accepted.Windows = make([]observability.Window, 0, len(batch.Windows))
	receipt := observability.BatchReceipt{}
	for index, window := range batch.Windows {
		registration, exists := registrations[window.Destination]
		if exists && (window.DestinationNamespace == "" || registration.namespace == window.DestinationNamespace) {
			accepted.Windows = append(accepted.Windows, window)
		} else {
			receipt.RejectedWindows = append(receipt.RejectedWindows, observability.RejectedWindow{
				Index: index, Reason: observability.DestinationUnregistered,
			})
		}
	}
	if len(accepted.Windows) > 0 {
		if err := s.dbClient.InsertNetworkBatch(c.Request.Context(), accepted, now); err != nil {
			if errors.Is(err, db.ErrNetworkWindowQuota) {
				c.Header("Retry-After", "30")
				c.JSON(http.StatusTooManyRequests, gin.H{"error": "network telemetry source quota exceeded"})
				return
			}
			log.FromContext(c.Request.Context()).Error(err, "Network telemetry batch write failed")
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "telemetry storage unavailable"})
			return
		}
	}
	if len(receipt.RejectedWindows) > 0 {
		c.JSON(http.StatusOK, receipt)
		return
	}
	c.Status(http.StatusNoContent)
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
