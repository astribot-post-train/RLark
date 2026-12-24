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
	"fmt"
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
	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/apps/rlark/pkg/auth/cert"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"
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
		return &v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Namespace: agentNamespaces[ref.ClusterID], Name: ref.Name, UID: typesUID(ref.UID)}}
	}
	kube := fake.NewSimpleClientset(clusterA, clusterB, newNode(nodeA), newNode(nodeB), newNode(nodeOtherCluster))
	srv := NewServer(Config{NetworkObservability: true})
	srv.networkAdmission.global = rate.NewLimiter(rate.Limit(100), 100)
	for i := range srv.networkAdmission.sources {
		srv.networkAdmission.sources[i] = rate.NewLimiter(rate.Limit(100), 100)
	}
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
		defer func() { _ = response.Body.Close() }()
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
	_ = disabledResponse.Body.Close()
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
	validBatch := makeBatch(nodeA, nodeB, observability.BusinessWindow{}, observability.ProbeWindow{Outcomes: []observability.ProbeOutcome{observability.ProbeTimedOut}, TimeoutCount: 1})
	body, err := json.Marshal(validBatch)
	require.NoError(t, err)
	status, _ = request(telemetryIdentity, batchPath, body)
	require.Equal(t, http.StatusNoContent, status)
	status, _ = request(telemetryIdentity, batchPath, body)
	require.Equal(t, http.StatusNoContent, status)
	count, err := database.NewSelect().Model((*db.NetworkWindow)(nil)).Where("source_uid = ?", nodeA.UID).Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, count, "the two window types each persist once after a retry")
	var responseBody []byte

	// A stale destination only rejects its own window in a mixed batch.
	staleDestination := nodeB
	staleDestination.UID = uuid.NewString()
	mixedBatch := makeTelemetryBatch(nodeA, "f7f7599d-74ec-47db-a1e1-ac06d21e0abe", []observability.Window{
		makeBusinessWindow(nodeB, 1, 123),
		makeProbeWindow(staleDestination, 2),
	})
	status, responseBody = request(telemetryIdentity, batchPath, mustJSON(t, mixedBatch))
	require.Equal(t, http.StatusOK, status)
	var mixedReceipt observability.BatchReceipt
	require.NoError(t, json.Unmarshal(responseBody, &mixedReceipt))
	require.Equal(t, observability.BatchReceipt{RejectedWindows: []observability.RejectedWindow{{Index: 1, Reason: observability.DestinationUnregistered}}}, mixedReceipt)
	status, responseBody = request(telemetryIdentity, batchPath, mustJSON(t, mixedBatch))
	require.Equal(t, http.StatusOK, status)
	require.NoError(t, json.Unmarshal(responseBody, &mixedReceipt))
	require.Equal(t, []observability.RejectedWindow{{Index: 1, Reason: observability.DestinationUnregistered}}, mixedReceipt.RejectedWindows)
	var mixedRows []db.NetworkWindow
	require.NoError(t, database.NewSelect().Model(&mixedRows).Where("source_uid = ? AND epoch = ?", nodeA.UID, mixedBatch.Epoch).Scan(ctx))
	require.Len(t, mixedRows, 1, "retry persists only the accepted window once")
	require.Equal(t, int64(123), mixedRows[0].Window.Business.UpBytes)
	require.Equal(t, int64(0), mixedRows[0].Window.Business.DownBytes)

	// A correct destination UID with the wrong owning namespace is rejected.
	wrongNamespaceBatch := makeTelemetryBatch(nodeA, "d04ca22c-d456-4d2c-8bb0-12402e73ac52", []observability.Window{
		makeBusinessWindowWithNamespace(nodeB, "agents-b", 1, 7),
		makeProbeWindow(nodeB, 2),
	})
	status, responseBody = request(telemetryIdentity, batchPath, mustJSON(t, wrongNamespaceBatch))
	require.Equal(t, http.StatusOK, status)
	require.NoError(t, json.Unmarshal(responseBody, &mixedReceipt))
	require.Equal(t, []observability.RejectedWindow{{Index: 0, Reason: observability.DestinationUnregistered}}, mixedReceipt.RejectedWindows)

	// A batch claiming a source UID different from the certificate is rejected.
	invalidSourceBatch := makeTelemetryBatch(nodeA, "c142c607-25b1-4058-9e59-a9c2bfb6341e", []observability.Window{
		makeBusinessWindow(nodeB, 1, 17),
		makeProbeWindow(nodeB, 2),
	})
	invalidSourceBatch.Source.UID = uuid.NewString()
	status, _ = request(telemetryIdentity, batchPath, mustJSON(t, invalidSourceBatch))
	require.Equal(t, http.StatusForbidden, status)
	invalidSourceRows, err := database.NewSelect().Model((*db.NetworkWindow)(nil)).Where("epoch = ?", invalidSourceBatch.Epoch).Count(ctx)
	require.NoError(t, err)
	require.Zero(t, invalidSourceRows)

	// Fully rejected destination sets acknowledge promptly and do not block a later healthy batch.
	allInvalidBatch := makeTelemetryBatch(nodeA, "a7bc03a2-ea04-4db3-89e4-fcf3bb9af72a", []observability.Window{
		makeBusinessWindow(staleDestination, 1, 19),
		makeProbeWindow(staleDestination, 2),
	})
	status, responseBody = request(telemetryIdentity, batchPath, mustJSON(t, allInvalidBatch))
	require.Equal(t, http.StatusOK, status)
	require.NoError(t, json.Unmarshal(responseBody, &mixedReceipt))
	require.Equal(t, []observability.RejectedWindow{
		{Index: 0, Reason: observability.DestinationUnregistered},
		{Index: 1, Reason: observability.DestinationUnregistered},
	}, mixedReceipt.RejectedWindows)
	allInvalidRows, err := database.NewSelect().Model((*db.NetworkWindow)(nil)).Where("epoch = ?", allInvalidBatch.Epoch).Count(ctx)
	require.NoError(t, err)
	require.Zero(t, allInvalidRows)
	healthyAfterReject := makeTelemetryBatch(nodeA, "2ee362e6-fb25-42c0-868e-444dbe72c3dd", []observability.Window{makeBusinessWindow(nodeB, 1, 31)})
	status, _ = request(telemetryIdentity, batchPath, mustJSON(t, healthyAfterReject))
	require.Equal(t, http.StatusNoContent, status)
	require.NoError(t, database.NewSelect().Model(&mixedRows).Where("source_uid = ? AND epoch = ?", nodeA.UID, healthyAfterReject.Epoch).Scan(ctx))
	require.Len(t, mixedRows, 1)
	require.Equal(t, int64(31), mixedRows[0].Window.Business.UpBytes)

	// A temporary storage failure returns a retryable response and accepts the same batch after recovery.
	retryBatch := makeTelemetryBatch(nodeA, "c93d73ef-f256-465a-85f1-22ecba98a67f", []observability.Window{makeBusinessWindow(nodeB, 1, 43)})
	retryToken := strings.ReplaceAll(uuid.NewString(), "-", "")
	functionName, triggerName := "network_retry_"+retryToken, "network_retry_"+retryToken
	_, err = database.ExecContext(ctx, fmt.Sprintf(`CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $body$
		BEGIN
			IF NEW.source_uid = '%s' AND NEW.epoch = '%s' THEN RAISE EXCEPTION 'injected temporary telemetry failure'; END IF;
			RETURN NEW;
		END
		$body$`, functionName, nodeA.UID, retryBatch.Epoch))
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, fmt.Sprintf("CREATE TRIGGER %s BEFORE INSERT ON network_windows FOR EACH ROW EXECUTE FUNCTION %s()", triggerName, functionName))
	require.NoError(t, err)
	status, _ = request(telemetryIdentity, batchPath, mustJSON(t, retryBatch))
	require.Equal(t, http.StatusServiceUnavailable, status)
	_, err = database.ExecContext(ctx, fmt.Sprintf("DROP TRIGGER %s ON network_windows", triggerName))
	require.NoError(t, err)
	_, err = database.ExecContext(ctx, fmt.Sprintf("DROP FUNCTION %s()", functionName))
	require.NoError(t, err)
	status, _ = request(telemetryIdentity, batchPath, mustJSON(t, retryBatch))
	require.Equal(t, http.StatusNoContent, status)
	require.NoError(t, database.NewSelect().Model(&mixedRows).Where("source_uid = ? AND epoch = ?", nodeA.UID, retryBatch.Epoch).Scan(ctx))
	require.Len(t, mixedRows, 1)
	require.Equal(t, int64(43), mixedRows[0].Window.Business.UpBytes)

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
	status, responseBody = request(admin, telemetryCertPath, issueBody)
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
	staleSourceBatch := makeTelemetryBatch(nodeA, uuid.NewString(), []observability.Window{
		makeBusinessWindow(nodeB, 1, 53),
		makeProbeWindow(nodeB, 2),
	})
	status, _ = request(telemetryIdentity, batchPath, mustJSON(t, staleSourceBatch))
	require.Equal(t, http.StatusForbidden, status)
	staleSourceRows, err := database.NewSelect().Model((*db.NetworkWindow)(nil)).Where("epoch = ?", staleSourceBatch.Epoch).Count(ctx)
	require.NoError(t, err)
	require.Zero(t, staleSourceRows, "neither window type persists for a replaced source UID")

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

// What the two handlers decide before the database: whose certificate is signed, and which windows of a batch are
// taken.
func TestNetworkTelemetryHandlersWithoutDatabase(t *testing.T) {
	ca, err := cert.GenerateCA(cert.GenerateTemplateCA())
	require.NoError(t, err)
	node := observability.NodeRef{ClusterID: "cluster-a", Name: "node-a", UID: uuid.NewString()}
	srv := NewServer(Config{NetworkObservability: true})
	srv.ca = []cert.Data{*ca}
	srv.rlarkClient = fake.NewSimpleClientset(
		&v1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: node.ClusterID, UID: "cluster-uid"}, Spec: v1alpha1.ClusterSpec{AgentNamespace: "agents-a"}},
		&v1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Namespace: "agents-a", Name: node.Name, UID: typesUID(node.UID)}},
	)
	call := func(handler gin.HandlerFunc, meta map[string]string, body any) *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(response)
		c.Request = httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(mustJSON(t, body)))
		c.Set(ContextKeyCertMeta, meta)
		handler(c)
		c.Writer.WriteHeaderNow()
		return response
	}

	admin := map[string]string{apis.MetaPermissionAdmin: "true"}
	csr, _, err := newTelemetryCSR()
	require.NoError(t, err)
	unknown := node
	unknown.UID = uuid.NewString()
	require.Equal(t, http.StatusBadRequest, call(srv.handleIssueNetworkCertificate, admin, map[string]any{"node": node, "csrPem": csr + csr}).Code)
	require.Equal(t, http.StatusForbidden, call(srv.handleIssueNetworkCertificate, admin, map[string]any{"node": unknown, "csrPem": csr}).Code)
	response := call(srv.handleIssueNetworkCertificate, admin, map[string]any{"node": node, "csrPem": csr})
	require.Equal(t, http.StatusCreated, response.Code)
	var issued struct {
		CertPEM string `json:"certPem"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &issued))
	leaf, err := cert.DecodeCertificateFromPEM([]byte(issued.CertPEM))
	require.NoError(t, err)
	meta, _ := cert.GetX509CertMeta(leaf)
	require.Equal(t, map[string]string{
		apis.MetaCertRole: observability.CertificateRole, observability.CertMetaCluster: node.ClusterID,
		observability.CertMetaClusterUID: "cluster-uid", observability.CertMetaNode: node.Name, observability.CertMetaNodeUID: node.UID,
	}, meta)

	windows := []observability.Window{makeBusinessWindow(unknown, 1, 19), makeProbeWindow(unknown, 2)}
	response = call(srv.handleNetworkBatch, meta, makeTelemetryBatch(node, uuid.NewString(), windows))
	require.Equal(t, http.StatusOK, response.Code)
	require.JSONEq(t, string(mustJSON(t, observability.BatchReceipt{RejectedWindows: []observability.RejectedWindow{
		{Index: 0, Reason: observability.DestinationUnregistered}, {Index: 1, Reason: observability.DestinationUnregistered},
	}})), response.Body.String())
	require.Equal(t, http.StatusForbidden, call(srv.handleNetworkBatch, meta, makeTelemetryBatch(unknown, uuid.NewString(), windows)).Code)

	accepted, receipt := splitWindows(makeTelemetryBatch(node, uuid.NewString(), []observability.Window{
		makeBusinessWindowWithNamespace(node, "agents-a", 1, 1), makeBusinessWindowWithNamespace(node, "agents-b", 2, 2), makeBusinessWindowWithNamespace(node, "", 3, 3),
	}), map[observability.NodeRef]networkClusterRegistration{node: {namespace: "agents-a"}})
	require.Len(t, accepted.Windows, 1)
	require.Equal(t, []observability.RejectedWindow{
		{Index: 1, Reason: observability.DestinationUnregistered}, {Index: 2, Reason: observability.DestinationUnregistered},
	}, receipt.RejectedWindows)
}

// agentNamespaces are the management namespaces of the test's clusters, which every window names with its destination.
var agentNamespaces = map[string]string{"cluster-a": "agents-a", "cluster-b": "agents-b"}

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
		{Sequence: 1, Destination: destination, DestinationNamespace: agentNamespaces[destination.ClusterID], Transport: observability.DirectTCP, RouteID: "test-route", Start: now.Add(-2 * time.Second), End: now.Add(-time.Second), Business: &business},
		{Sequence: 2, Destination: destination, DestinationNamespace: agentNamespaces[destination.ClusterID], Transport: observability.DirectTCP, RouteID: "test-route", Start: now.Add(-2 * time.Second), End: now.Add(-time.Second), Probe: &probe},
	}}
}

func makeTelemetryBatch(source observability.NodeRef, epoch string, windows []observability.Window) observability.Batch {
	return observability.Batch{Version: observability.BatchVersion, Source: source, Epoch: epoch, Windows: windows}
}

func makeBusinessWindow(destination observability.NodeRef, sequence int64, upBytes int64) observability.Window {
	return makeBusinessWindowWithNamespace(destination, agentNamespaces[destination.ClusterID], sequence, upBytes)
}

func makeBusinessWindowWithNamespace(destination observability.NodeRef, namespace string, sequence int64, upBytes int64) observability.Window {
	now := time.Now().UTC().Truncate(time.Second)
	return observability.Window{
		Sequence: sequence, Destination: destination, DestinationNamespace: namespace,
		Transport: observability.DirectTCP, RouteID: "test-route", Start: now.Add(-2 * time.Second), End: now.Add(-time.Second),
		Business: &observability.BusinessWindow{UpBytes: upBytes},
	}
}

func makeProbeWindow(destination observability.NodeRef, sequence int64) observability.Window {
	now := time.Now().UTC().Truncate(time.Second)
	return observability.Window{
		Sequence: sequence, Destination: destination, DestinationNamespace: agentNamespaces[destination.ClusterID], Transport: observability.DirectTCP,
		RouteID: "test-route", Start: now.Add(-2 * time.Second), End: now.Add(-time.Second),
		Probe: &observability.ProbeWindow{Outcomes: []observability.ProbeOutcome{observability.ProbeTimedOut}, TimeoutCount: 1},
	}
}

func makeQuotaBatch(source, destination observability.NodeRef, epoch string, firstSequence int64, count int, routeID string) observability.Batch {
	now := time.Now().UTC().Truncate(time.Second)
	windows := make([]observability.Window, 0, count)
	for sequence := firstSequence; sequence < firstSequence+int64(count); sequence++ {
		windows = append(windows, observability.Window{
			Sequence: sequence, Destination: destination, DestinationNamespace: agentNamespaces[destination.ClusterID], Transport: observability.SSHRelay, RouteID: routeID,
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
