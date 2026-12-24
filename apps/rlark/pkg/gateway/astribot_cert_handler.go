package gateway

// Agent certificates as this site issues and revokes them: the official handleSignAgentCert ends in
// respondAgentCertStored, and router.go routes POST /certificates/revoke to handleRevokeCertificateViaServer (the
// official handler of that route is an unregistered stub).

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning/ownership"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/registry"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

type agentCertWithPullSecretsResponse struct {
	signAgentCertResponse
	// ImagePullSecrets are the image registry credentials the cluster is given (their cluster selection takes it in):
	// whoever installs the agent puts them in before it starts, as its own image is pulled with them; the agent then
	// delivers each under its own name.
	ImagePullSecrets []registry.ImagePullSecret `json:"image_pull_secrets"`
}

// respondAgentCertStored ends the official handleSignAgentCert: it answers only once the signed certificate's Secret
// is stored, and adds the cluster's image registry credentials.
func (g *Gateway) respondAgentCertStored(c *gin.Context, cert signAgentCertResponse) {
	logger := log.FromContext(c.Request.Context())
	secret := ownership.AgentCertificate(cert.ClusterID, []byte(cert.CACert), []byte(cert.AgentCert), []byte(cert.AgentKey))
	if err := ownership.StoreAgentCertificate(c.Request.Context(), g.managementSecrets(), secret); err != nil {
		logger.Error(err, "failed to store agent cert secret")
		respondError(c, http.StatusInternalServerError, CodeInternalError, "failed to persist agent certificate")
		return
	}
	logger.Info("agent cert stored as secret", "cluster_id", cert.ClusterID)

	pullSecrets, err := g.imagePullSecretsOf(c.Request.Context(), cert.ClusterID)
	if err != nil {
		logger.Error(err, "failed to read the cluster's image registry credentials")
		respondError(c, http.StatusInternalServerError, CodeInternalError, "failed to read the cluster's image registry credentials")
		return
	}
	c.JSON(http.StatusOK, agentCertWithPullSecretsResponse{signAgentCertResponse: cert, ImagePullSecrets: pullSecrets})
}

// handleRevokeCertificateViaServer has the Server revoke the certificate and answers once the Server confirms the
// revocation is stored.
func (g *Gateway) handleRevokeCertificateViaServer(c *gin.Context) {
	var req struct {
		CertType     string `json:"cert_type" binding:"required"`
		SerialNumber string `json:"serial_number" binding:"required"`
		SubjectKeyID string `json:"subject_key_id" binding:"required"`
		Reason       string `json:"reason"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	if err := c.ShouldBindJSON(&req); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequestBody, "certificate identity is required")
		return
	}
	respondResult(c, gin.H{"persisted": true}, g.revokeOnServer(c.Request.Context(), req))
}

// revokeOnServer passes the certificate's identity on; nil once the Server has stored its revocation.
func (g *Gateway) revokeOnServer(ctx context.Context, identity any) *refuse.Refusal {
	if g.config.ServerAddress == "" {
		return refuse.New(http.StatusServiceUnavailable, CodeNotConfigured, "server is not configured")
	}
	body, _ := json.Marshal(identity)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	address := strings.TrimSuffix(g.config.ServerAddress, "/") + "/api/revoke"
	resp, err := postJSON(ctx, &http.Client{Transport: g.serverTransport}, address, bytes.NewReader(body), nil)
	if err != nil {
		return refuse.Unavailable("server revocation request failed; outcome may be unknown")
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusBadRequest:
		return refuse.New(http.StatusBadRequest, CodeInvalidRequestBody, "invalid certificate identity")
	}
	return refuse.Unavailable("server could not confirm revocation")
}
