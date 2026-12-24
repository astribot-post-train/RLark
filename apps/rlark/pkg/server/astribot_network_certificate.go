package server

import (
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// handleIssueNetworkCertificate signs a node's telemetry certificate, bound to the node and cluster instances
// registered now.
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
	csr, err := parseNodeCSR(request.Node, request.CSR)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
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
	template := networkCertificate(request.Node, registration.uid, csr.PublicKey, serial, time.Now().UTC())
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

// parseNodeCSR reads the one PEM certificate request asked for node and checks its signature.
func parseNodeCSR(node observability.NodeRef, request string) (*x509.CertificateRequest, error) {
	block, rest := pem.Decode([]byte(request))
	if !node.Valid() || block == nil || block.Type != "CERTIFICATE REQUEST" || len(rest) != 0 {
		return nil, errors.New("valid node and PEM certificate request required")
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil || csr.CheckSignature() != nil {
		return nil, errors.New("invalid certificate request signature")
	}
	return csr, nil
}

// networkCertificate is a day's client certificate for telemetry intake only.
func networkCertificate(node observability.NodeRef, clusterUID string, publicKey any, serial *big.Int, now time.Time) *x509.Certificate {
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: observability.CertificateRole},
		NotBefore:    now.Add(-time.Minute), NotAfter: now.Add(24 * time.Hour),
		PublicKey:             publicKey,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		SubjectKeyId:          []byte(uuid.NewString()),
		BasicConstraintsValid: true,
	}
	cert.SetX509CertMeta(template, map[string]string{
		apis.MetaCertRole:                observability.CertificateRole,
		observability.CertMetaCluster:    node.ClusterID,
		observability.CertMetaClusterUID: clusterUID,
		observability.CertMetaNode:       node.Name,
		observability.CertMetaNodeUID:    node.UID,
	})
	return template
}
