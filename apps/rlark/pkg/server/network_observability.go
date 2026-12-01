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
	"io"
	"math/big"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/network/observability"
)

const (
	networkTelemetryRole = "network-telemetry"
	networkBatchPath     = "/api/network-telemetry/v1alpha1/batches"
	networkCluster       = "network-cluster"
	networkNode          = "network-node"
	networkNodeUID       = "network-node-uid"
)

var errNetworkNodeUnregistered = errors.New("node instance is not registered")

func decodeNetworkRequest(c *gin.Context, dst any, limit int64) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err == nil {
		if err := decoder.Decode(new(any)); err == io.EOF {
			return true
		}
	}
	c.JSON(http.StatusBadRequest, gin.H{"error": "invalid network telemetry request"})
	return false
}

func (s *Server) verifyNetworkNodes(ctx context.Context, refs map[observability.NodeRef]struct{}) error {
	client := s.rlarkClient.RlinfV1alpha1()
	clusters, err := client.Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list network telemetry clusters: %w", err)
	}
	namespaces := make(map[string]string, len(clusters.Items))
	claims := make(map[string]int, len(clusters.Items))
	for _, cluster := range clusters.Items {
		claims[cluster.Spec.AgentNamespace]++
		if cluster.DeletionTimestamp.IsZero() && !cluster.Spec.Delisted {
			namespaces[cluster.Name] = cluster.Spec.AgentNamespace
		}
	}
	for ref := range refs {
		namespace := namespaces[ref.ClusterID]
		if namespace == "" || claims[namespace] != 1 {
			return errNetworkNodeUnregistered
		}
		node, err := client.Nodes(namespace).Get(ctx, ref.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			return errNetworkNodeUnregistered
		}
		if err != nil {
			return fmt.Errorf("read network telemetry node: %w", err)
		}
		if string(node.UID) != ref.UID || !node.DeletionTimestamp.IsZero() {
			return errNetworkNodeUnregistered
		}
	}
	return nil
}

func (s *Server) authorizeNetworkNodes(c *gin.Context, refs map[observability.NodeRef]struct{}) bool {
	err := s.verifyNetworkNodes(c.Request.Context(), refs)
	if err == nil {
		return true
	}
	if errors.Is(err, errNetworkNodeUnregistered) {
		c.JSON(http.StatusForbidden, gin.H{"error": errNetworkNodeUnregistered.Error()})
	} else {
		log.FromContext(c.Request.Context()).Error(err, "Network telemetry registration lookup failed")
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "node registration unavailable"})
	}
	return false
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
	if !s.authorizeNetworkNodes(c, map[observability.NodeRef]struct{}{request.Node: {}}) {
		return
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil || serial.Sign() == 0 || len(s.ca) == 0 {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "certificate signing unavailable"})
		return
	}
	now := time.Now().UTC()
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: networkTelemetryRole},
		NotBefore:    now.Add(-time.Minute), NotAfter: now.Add(24 * time.Hour),
		PublicKey:    csr.PublicKey,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		SubjectKeyId: []byte(uuid.NewString()),
	}
	cert.SetX509CertMeta(template, map[string]string{
		apis.MetaCertRole: networkTelemetryRole,
		networkCluster:    request.Node.ClusterID,
		networkNode:       request.Node.Name,
		networkNodeUID:    request.Node.UID,
	})
	certificate, err := s.ca[0].SignX509Certificate(template)
	if err != nil {
		log.FromContext(c.Request.Context()).Error(err, "Network telemetry certificate signing failed")
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "certificate signing unavailable"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusCreated, gin.H{"certPem": string(certificate), "expiresAt": template.NotAfter})
}

func (s *Server) handleNetworkBatch(c *gin.Context) {
	meta := GetCertMetaFromContext(c)
	if meta[apis.MetaCertRole] != networkTelemetryRole {
		c.JSON(http.StatusForbidden, gin.H{"error": "node telemetry certificate required"})
		return
	}
	var batch observability.Batch
	if !decodeNetworkRequest(c, &batch, observability.MaxBatchBytes) {
		return
	}
	source := observability.NodeRef{ClusterID: meta[networkCluster], Name: meta[networkNode], UID: meta[networkNodeUID]}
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
	if !s.authorizeNetworkNodes(c, refs) {
		return
	}
	if err := s.dbClient.InsertNetworkBatch(c.Request.Context(), batch, now); err != nil {
		log.FromContext(c.Request.Context()).Error(err, "Network telemetry batch write failed")
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "telemetry storage unavailable"})
		return
	}
	c.Status(http.StatusNoContent)
}

// Cleanup continues after an operator switches the preview off.
func (s *Server) cleanupNetworkWindows(ctx context.Context) {
	logger := log.FromContext(ctx)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			queryCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			err := s.dbClient.DeleteExpiredNetworkWindows(queryCtx, now.Add(-observability.Retention))
			cancel()
			if err != nil && ctx.Err() == nil {
				logger.Error(err, "Network telemetry retention cleanup failed")
			}
		}
	}
}
