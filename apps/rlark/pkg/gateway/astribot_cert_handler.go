package gateway

// Agent certificates as this site issues and revokes them: the official handleSignAgentCert ends in
// respondAgentCertStored, and router.go routes POST /certificates/revoke to handleRevokeCertificateViaServer (the
// official handler of that route is an unregistered stub).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning/ownership"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/registry"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"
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
	err := g.storeProvisionAgentCertSecret(c.Request.Context(), cert.ClusterID,
		[]byte(cert.CACert), []byte(cert.AgentCert), []byte(cert.AgentKey), "")
	if err != nil {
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

// storeProvisionAgentCertSecret creates the cluster's agent certificate Secret, or replaces the certificate in the one
// that is already this cluster's; a Secret of that name which is not is left alone and reported. A provision's
// certificate (provisionUID) is written as that provision's credential.
func (g *Gateway) storeProvisionAgentCertSecret(
	ctx context.Context, clusterID string, caCert, agentCert, agentKey []byte, provisionUID types.UID,
) error {
	secretName := "rlark-agent-cert-" + clusterID
	namespace := g.managementNamespace()
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      secretName,
			Namespace: namespace,
			Labels: map[string]string{
				common.AgentCertLabelKey: common.AgentCertLabelValue,
			},
			Annotations: map[string]string{
				"rlark.io/cluster-id": clusterID,
			},
		},
		Data: map[string][]byte{
			"ca.crt":  caCert,
			"tls.crt": agentCert,
			"tls.key": agentKey,
		},
	}
	secrets := g.rawClient.CoreV1().Secrets(namespace)
	if provisionUID != "" {
		return ownership.WriteCredential(ctx, secrets, secret, provisionUID)
	}
	_, err := secrets.Create(ctx, secret, metav1.CreateOptions{})
	if err == nil {
		return nil
	}
	if !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create secret %s: %w", secretName, err)
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		existing, err := secrets.Get(ctx, secretName, metav1.GetOptions{})
		if err != nil {
			return fmt.Errorf("get secret %s: %w", secretName, err)
		}
		if existing.Labels[common.AgentCertLabelKey] != common.AgentCertLabelValue || existing.Annotations["rlark.io/cluster-id"] != clusterID {
			return fmt.Errorf("secret %s ownership conflict", secretName)
		}
		maps.Copy(existing.Data, secret.Data)
		ownership.UnbindCredential(existing)
		_, err = secrets.Update(ctx, existing, metav1.UpdateOptions{})
		return err
	})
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
	if refused := g.revokeOnServer(c.Request.Context(), req); refused != nil {
		respondRefusal(c, refused)
		return
	}
	c.JSON(http.StatusOK, gin.H{"persisted": true})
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
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return refuse.New(http.StatusServiceUnavailable, CodeNotConfigured, "invalid server address")
	}
	request.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Transport: g.serverTransport}).Do(request)
	if err != nil {
		return refuse.Unavailable("server revocation request failed; outcome may be unknown")
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusBadRequest:
		return refuse.New(http.StatusBadRequest, CodeInvalidRequestBody, "invalid certificate identity")
	default:
		return refuse.Unavailable("server could not confirm revocation")
	}
	var receipt struct {
		Persisted bool `json:"persisted"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&receipt); err != nil || !receipt.Persisted {
		return refuse.Unavailable("server did not confirm durable revocation; outcome may be unknown")
	}
	return nil
}
