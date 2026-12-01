package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	"github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/rlinf/rlark/apps/rlark/pkg/network/observability"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestNetworkObservabilityHTTPSRegression(t *testing.T) {
	dsn := os.Getenv("RLARK_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set RLARK_TEST_POSTGRES_DSN to an isolated PostgreSQL database")
	}
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	port, err := strconv.Atoi(parsed.Port())
	require.NoError(t, err)
	cfg := db.DefaultConfig()
	cfg.Host, cfg.Port = parsed.Hostname(), port
	cfg.Database, cfg.User = strings.TrimPrefix(parsed.Path, "/"), parsed.User.Username()
	cfg.Password, _ = parsed.User.Password()
	database, err := db.Open(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, database.Close()) })
	require.NoError(t, database.Migrate(ctx))

	ca, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	nodeA := observability.NodeRef{ClusterID: "cluster-a", Name: "node-a", UID: uuid.NewString()}
	nodeB := observability.NodeRef{ClusterID: "cluster-a", Name: "node-b", UID: uuid.NewString()}
	nodeOtherCluster := observability.NodeRef{ClusterID: "cluster-b", Name: "node-c", UID: uuid.NewString()}
	clusterAUID, clusterBUID := types.UID(uuid.NewString()), types.UID(uuid.NewString())
	clusterA := &v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: nodeA.ClusterID, UID: clusterAUID}, Spec: v1alpha1.ClusterSpec{AgentNamespace: "agents-a"}}
	clusterB := &v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: nodeOtherCluster.ClusterID, UID: clusterBUID}, Spec: v1alpha1.ClusterSpec{AgentNamespace: "agents-b"}}
	newNode := func(ref observability.NodeRef) *v1alpha1.Node {
		return &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Namespace: map[string]string{"cluster-a": "agents-a", "cluster-b": "agents-b"}[ref.ClusterID], Name: ref.Name, UID: typesUID(ref.UID)}}
	}
	kube := fake.NewSimpleClientset(clusterA, clusterB, newNode(nodeA), newNode(nodeB), newNode(nodeOtherCluster))
	srv := NewServer(Config{NetworkObservability: true})
	srv.ca = []cert.Data{*ca}
	srv.dbClient = database
	srv.rcStore = db.NewRevokedCertificateStore(database.DB)
	srv.rlarkClient = kube
	router := gin.New()
	srv.registerHTTPSHandlers(router)
	pool := x509.NewCertPool()
	pool.AddCert(ca.Cert)
	testServer := httptest.NewUnstartedServer(router)
	testServer.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool, MinVersion: tls.VersionTLS12}
	testServer.StartTLS()
	t.Cleanup(testServer.Close)

	request := func(identity *cert.Data, path string, body []byte) (int, []byte) {
		t.Helper()
		transport := testServer.Client().Transport.(*http.Transport).Clone()
		pair, pairErr := tls.X509KeyPair(identity.CertPEM, identity.KeyPEM)
		require.NoError(t, pairErr)
		transport.TLSClientConfig.Certificates = []tls.Certificate{pair}
		client := &http.Client{Transport: transport}
		defer transport.CloseIdleConnections()
		response, requestErr := client.Post(testServer.URL+path, "application/json", bytes.NewReader(body))
		require.NoError(t, requestErr)
		defer response.Body.Close()
		var data bytes.Buffer
		_, err := data.ReadFrom(response.Body)
		require.NoError(t, err)
		return response.StatusCode, data.Bytes()
	}
	disabledServer := NewServer(Config{})
	disabledRouter := gin.New()
	disabledServer.registerHTTPSHandlers(disabledRouter)
	disabledHTTP := httptest.NewUnstartedServer(disabledRouter)
	disabledHTTP.TLS = &tls.Config{ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool, MinVersion: tls.VersionTLS12}
	disabledHTTP.StartTLS()
	t.Cleanup(disabledHTTP.Close)
	admin, err := cert.Sign(ca, "x509", map[string]string{apis.MetaPermissionAdmin: "true"})
	require.NoError(t, err)
	disabledTransport := disabledHTTP.Client().Transport.(*http.Transport).Clone()
	adminPair, err := tls.X509KeyPair(admin.CertPEM, admin.KeyPEM)
	require.NoError(t, err)
	disabledTransport.TLSClientConfig.Certificates = []tls.Certificate{adminPair}
	disabledClient := &http.Client{Transport: disabledTransport}
	disabledResponse, err := disabledClient.Post(disabledHTTP.URL+"/api/network-telemetry/v1alpha1/certificates", "application/json", bytes.NewReader([]byte(`{}`)))
	require.NoError(t, err)
	disabledResponse.Body.Close()
	disabledTransport.CloseIdleConnections()
	require.Equal(t, http.StatusNotFound, disabledResponse.StatusCode, "the preview route stays absent when disabled by default")
	telemetryCertPath := "/api/network-telemetry/v1alpha1/certificates"
	batchPath := "/api/network-telemetry/v1alpha1/batches"
	csr, csrKey, err := newTelemetryCSR()
	require.NoError(t, err)
	issueBody, err := json.Marshal(map[string]any{"node": nodeA, "csrPem": csr})
	require.NoError(t, err)
	status, csrPEM := request(admin, telemetryCertPath, issueBody)
	require.Equal(t, http.StatusCreated, status)
	var issued struct {
		CertPEM      string `json:"certPem"`
		SerialNumber string `json:"serialNumber"`
		SubjectKeyID string `json:"subjectKeyId"`
	}
	require.NoError(t, json.Unmarshal(csrPEM, &issued))
	require.NotEmpty(t, issued.SerialNumber)
	require.NotEmpty(t, issued.SubjectKeyID)
	issuedLeaf, err := cert.DecodeCertificateFromPEM([]byte(issued.CertPEM))
	require.NoError(t, err)
	require.Equal(t, issuedLeaf.SerialNumber.String(), issued.SerialNumber)
	require.Equal(t, hex.EncodeToString(issuedLeaf.SubjectKeyId), issued.SubjectKeyID)
	telemetryIdentity, err := cert.LoadData([]byte(issued.CertPEM), csrKey)
	require.NoError(t, err)
	firstIssued := issued
	firstTelemetryIdentity := telemetryIdentity

	// A role-bearing non-admin Agent cannot use certificate issuance.
	agentIdentity, err := cert.Sign(ca, "x509", map[string]string{
		apis.MetaCertRole: "agent", apis.MetaAgentID: nodeA.ClusterID,
		apis.MetaNamespace: "agents-a", apis.MetaKubernetesImpersonation: "system:serviceaccount:agents-a:rlark-agent",
	})
	require.NoError(t, err)
	status, _ = request(agentIdentity, telemetryCertPath, issueBody)
	require.Equal(t, http.StatusForbidden, status)

	// A zero-byte business window is distinct from an empty probe sample.
	validBatch := makeBatch(nodeA, nodeB, observability.BusinessWindow{}, observability.ProbeWindow{TimeoutCount: 1})
	body, err := json.Marshal(validBatch)
	require.NoError(t, err)
	status, _ = request(telemetryIdentity, batchPath, body)
	require.Equal(t, http.StatusNoContent, status)
	status, _ = request(telemetryIdentity, batchPath, body)
	require.Equal(t, http.StatusNoContent, status)
	count, err := database.NewSelect().Model((*db.NetworkWindow)(nil)).Where("source_uid = ?", nodeA.UID).Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, count, "the two window types each persist once after a retry")

	// An oversized request is rejected at the normal HTTPS route boundary.
	status, _ = request(telemetryIdentity, batchPath, bytes.Repeat([]byte(" "), observability.MaxBatchBytes+1))
	require.Equal(t, http.StatusRequestEntityTooLarge, status)

	// Even a node in the same cluster cannot be claimed as the certificate source.
	spoofed := validBatch
	spoofed.Source = nodeB
	body, err = json.Marshal(spoofed)
	require.NoError(t, err)
	status, _ = request(telemetryIdentity, batchPath, body)
	require.Equal(t, http.StatusForbidden, status)

	// A shared Agent identity has no telemetry role or node instance binding.
	status, _ = request(agentIdentity, batchPath, mustJSON(t, validBatch))
	require.Equal(t, http.StatusForbidden, status)

	// Issuing a second certificate for the same Node UID leaves the old one
	// usable until the operator explicitly revokes it.
	csr, csrKey, err = newTelemetryCSR()
	require.NoError(t, err)
	issueBody, err = json.Marshal(map[string]any{"node": nodeA, "csrPem": csr})
	require.NoError(t, err)
	status, responseBody := request(admin, telemetryCertPath, issueBody)
	require.Equal(t, http.StatusCreated, status)
	require.NoError(t, json.Unmarshal(responseBody, &issued))
	telemetryIdentity, err = cert.LoadData([]byte(issued.CertPEM), csrKey)
	require.NoError(t, err)
	time.Sleep(time.Second)
	status, _ = request(firstTelemetryIdentity, batchPath, mustJSON(t, validBatch))
	require.Equal(t, http.StatusNoContent, status, "same Node UID does not implicitly revoke older credentials")
	revokeBody := mustJSON(t, RevokeCertRequest{CertType: "x509", SerialNumber: firstIssued.SerialNumber, SubjectKeyID: firstIssued.SubjectKeyID})
	status, _ = request(admin, "/api/revoke", revokeBody)
	require.Equal(t, http.StatusOK, status)
	status, _ = request(firstTelemetryIdentity, batchPath, mustJSON(t, validBatch))
	require.Equal(t, http.StatusUnauthorized, status)
	time.Sleep(time.Second)
	status, _ = request(telemetryIdentity, batchPath, mustJSON(t, validBatch))
	require.Equal(t, http.StatusNoContent, status, "revoking the old certificate keeps the replacement credential usable")

	// Ambiguous authoritative namespace claims reject certificate issuance.
	clusterDuplicate := &v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "cluster-duplicate", UID: types.UID(uuid.NewString())}, Spec: v1alpha1.ClusterSpec{AgentNamespace: "agents-a"}}
	require.NoError(t, kube.Tracker().Add(clusterDuplicate))
	status, _ = request(admin, telemetryCertPath, issueBody)
	require.Equal(t, http.StatusForbidden, status)
	status, _ = request(telemetryIdentity, batchPath, mustJSON(t, validBatch))
	require.Equal(t, http.StatusForbidden, status)

	// Remove the second claim before testing node and cluster replacement.
	clusterDuplicateKey := v1alpha1.SchemeGroupVersion.WithResource("clusters")
	require.NoError(t, kube.Tracker().Delete(clusterDuplicateKey, "", "cluster-duplicate"))
	// Recreating a node with the same name but a new UID invalidates old identity.
	replacement := newNode(nodeA)
	replacement.UID = types.UID(uuid.NewString())
	require.NoError(t, kube.Tracker().Update(v1alpha1.SchemeGroupVersion.WithResource("nodes"), replacement, "agents-a"))
	time.Sleep(time.Second)
	status, _ = request(telemetryIdentity, batchPath, mustJSON(t, validBatch))
	require.Equal(t, http.StatusForbidden, status)

	// A fresh node identity is used to exercise per-source quota and cluster UID checks.
	csr, csrKey, err = newTelemetryCSR()
	require.NoError(t, err)
	quotaIssueBody := mustJSON(t, map[string]any{"node": nodeB, "csrPem": csr})
	status, responseBody = request(admin, telemetryCertPath, quotaIssueBody)
	require.Equal(t, http.StatusCreated, status)
	require.NoError(t, json.Unmarshal(responseBody, &issued))
	quotaIdentity, err := cert.LoadData([]byte(issued.CertPEM), csrKey)
	require.NoError(t, err)

	quotaEpoch := uuid.NewString()
	for firstSequence := int64(1); firstSequence <= db.MaxNetworkWindowsPerSource; firstSequence += observability.MaxWindowsPerBatch {
		remaining := int(db.MaxNetworkWindowsPerSource - firstSequence + 1)
		windowCount := min(observability.MaxWindowsPerBatch, remaining)
		seed := makeQuotaBatch(nodeB, nodeOtherCluster, quotaEpoch, firstSequence, windowCount, "quota-seed")
		require.NoError(t, database.InsertNetworkBatch(ctx, seed, time.Now().UTC()))
	}
	oversizedBatch := makeQuotaBatch(nodeB, nodeOtherCluster, uuid.NewString(), 1, 1, "quota-request")
	status, _ = request(quotaIdentity, batchPath, bytes.Repeat([]byte(" "), observability.MaxBatchBytes+1))
	require.Equal(t, http.StatusRequestEntityTooLarge, status)
	status, responseBody = request(quotaIdentity, batchPath, mustJSON(t, oversizedBatch))
	require.Equal(t, http.StatusTooManyRequests, status)
	require.Contains(t, string(responseBody), "source quota exceeded")

	// A same-name Cluster object with a new UID invalidates its old telemetry certificate.
	clusterReplacement := clusterA.DeepCopy()
	clusterReplacement.UID = types.UID(uuid.NewString())
	require.NoError(t, kube.Tracker().Update(v1alpha1.SchemeGroupVersion.WithResource("clusters"), clusterReplacement, ""))
	status, _ = request(quotaIdentity, batchPath, mustJSON(t, oversizedBatch))
	require.Equal(t, http.StatusForbidden, status)
}

func newTelemetryCSR() (string, []byte, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return "", nil, err
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: "node-telemetry"}}, key)
	if err != nil {
		return "", nil, err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})), pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), nil
}

func makeBatch(source, destination observability.NodeRef, business observability.BusinessWindow, probe observability.ProbeWindow) observability.Batch {
	now := time.Now().UTC().Truncate(time.Second)
	return observability.Batch{Version: observability.BatchVersion, Source: source, Epoch: "f4df3c02-0460-4ee6-a40d-42294950ed05", Windows: []observability.Window{
		{Sequence: 1, Destination: destination, Transport: observability.DirectTCP, RouteID: "test-route", Start: now.Add(-2 * time.Second), End: now.Add(-time.Second), Business: &business},
		{Sequence: 2, Destination: destination, Transport: observability.DirectTCP, RouteID: "test-route", Start: now.Add(-2 * time.Second), End: now.Add(-time.Second), Probe: &probe},
	}}
}

func makeQuotaBatch(source, destination observability.NodeRef, epoch string, firstSequence int64, count int, routeID string) observability.Batch {
	now := time.Now().UTC().Truncate(time.Second)
	windows := make([]observability.Window, 0, count)
	for sequence := firstSequence; sequence < firstSequence+int64(count); sequence++ {
		windows = append(windows, observability.Window{
			Sequence: sequence, Destination: destination, Transport: observability.SSHRelay, RouteID: routeID,
			Start: now.Add(-2 * time.Second), End: now.Add(-time.Second), Business: &observability.BusinessWindow{},
		})
	}
	return observability.Batch{Version: observability.BatchVersion, Source: source, Epoch: epoch, Windows: windows}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	body, err := json.Marshal(value)
	require.NoError(t, err)
	return body
}

func typesUID(value string) types.UID { return types.UID(value) }
