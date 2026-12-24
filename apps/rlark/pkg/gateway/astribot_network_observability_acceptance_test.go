package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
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
	versionedfake "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	v1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/rlinf/rlark/apps/rlark/astribot/network/pathhealth"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

func TestNetworkObservabilityRoutesShareCapturedSnapshot(t *testing.T) {
	dsn := os.Getenv("RLARK_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set RLARK_TEST_POSTGRES_DSN to an isolated PostgreSQL database")
	}
	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	port, err := strconv.Atoi(parsed.Port())
	require.NoError(t, err)
	dbConfig := db.DefaultConfig()
	dbConfig.Host, dbConfig.Port = parsed.Hostname(), port
	dbConfig.Database, dbConfig.User = strings.TrimPrefix(parsed.Path, "/"), parsed.User.Username()
	dbConfig.Password, _ = parsed.User.Password()
	database, err := db.Open(dbConfig)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, database.Close()) })
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	require.NoError(t, database.Migrate(ctx))

	clusterID := "acceptance-cluster"
	source := observability.NodeRef{ClusterID: clusterID, Name: "source", UID: uuid.NewString()}
	destination := observability.NodeRef{ClusterID: clusterID, Name: "destination", UID: uuid.NewString()}
	cluster := &v1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: clusterID, UID: types.UID(uuid.NewString())}, Spec: v1.ClusterSpec{AgentNamespace: "agents-a"}}
	node := func(ref observability.NodeRef) *v1.Node {
		return &v1.Node{ObjectMeta: metav1.ObjectMeta{Namespace: "agents-a", Name: ref.Name, UID: types.UID(ref.UID)}}
	}
	gateway := &Gateway{
		config:        Config{AstribotConfig: AstribotConfig{NetworkObservability: true}, JWTTokenTTL: time.Hour},
		jwtSigningKey: []byte("01234567890123456789012345678901"),
		kubeClient:    versionedfake.NewSimpleClientset(cluster, node(source), node(destination)),
		dbClient:      database,
		astribotState: astribotState{stationClient: stationHandlerClient(stationHandlerCluster(clusterID, "agents-a"))},
	}
	token, _, err := gateway.issueJWT("acceptance-admin", "admin")
	require.NoError(t, err)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	gateway.RegisterRoutes(router)
	call := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, path, nil)
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		return response
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	batch := observability.Batch{
		Version: observability.BatchVersion, Source: source, Epoch: uuid.NewString(),
		Windows: []observability.Window{
			{Sequence: 1, Destination: destination, Transport: observability.DirectTCP, RouteID: "zero-business", Start: now.Add(-10 * time.Second), End: now.Add(-time.Second), BusinessConfigured: true, Business: &observability.BusinessWindow{}},
			{Sequence: 1, Destination: destination, Transport: observability.DirectTCP, RouteID: "probe-only", Start: now.Add(-10 * time.Second), End: now.Add(-time.Second), Probe: &observability.ProbeWindow{Outcomes: []observability.ProbeOutcome{observability.ProbeSucceeded}, RTTMicroseconds: []int64{1000}}},
		},
	}
	require.NoError(t, database.InsertNetworkBatch(ctx, batch, now))

	overviewResponse := call("/api/v1/network/overview?cluster=" + clusterID + "&node=" + source.UID)
	require.Equal(t, http.StatusOK, overviewResponse.Code, overviewResponse.Body.String())
	var overview networkOverviewResponse
	require.NoError(t, json.Unmarshal(overviewResponse.Body.Bytes(), &overview))
	require.NotEmpty(t, overview.SnapshotID)
	require.Len(t, overview.Paths, 2)
	var zeroBusinessPath, probeOnlyPath pathhealth.Path
	for _, path := range overview.Paths {
		if path.BusinessExpected && path.Business != nil {
			zeroBusinessPath = path
		}
		if path.ProbeConfigured && path.Business == nil {
			probeOnlyPath = path
		}
	}
	require.NotEmpty(t, zeroBusinessPath.PathID)
	require.EqualValues(t, 0, zeroBusinessPath.Business.UpBPS)
	require.NotEmpty(t, probeOnlyPath.PathID)
	require.Nil(t, probeOnlyPath.Business, "a missing business observation must not become a zero sample")

	late := batch
	late.Epoch = uuid.NewString()
	late.Windows = []observability.Window{{Sequence: 1, Destination: destination, Transport: observability.DirectTCP, RouteID: "late-write", Start: now.Add(-10 * time.Second), End: now.Add(-time.Second), Business: &observability.BusinessWindow{UpBytes: 100}}}
	require.NoError(t, database.InsertNetworkBatch(ctx, late, now))

	pathsResponse := call("/api/v1/network/paths?snapshotId=" + overview.SnapshotID + "&cluster=" + clusterID + "&node=" + source.UID + "&sort=upBps&order=desc&limit=1")
	require.Equal(t, http.StatusOK, pathsResponse.Code, pathsResponse.Body.String())
	var firstPage struct {
		SnapshotID string            `json:"snapshotId"`
		Items      []pathhealth.Path `json:"items"`
		NextCursor *string           `json:"nextCursor"`
		Total      int               `json:"total"`
	}
	require.NoError(t, json.Unmarshal(pathsResponse.Body.Bytes(), &firstPage))
	require.Equal(t, overview.SnapshotID, firstPage.SnapshotID)
	require.Equal(t, 2, firstPage.Total, "a later committed write is outside the overview snapshot")
	require.Len(t, firstPage.Items, 1)
	require.NotNil(t, firstPage.NextCursor)
	require.Equal(t, zeroBusinessPath.PathID, firstPage.Items[0].PathID, "zero business sorts ahead of a missing business sample")

	secondPageResponse := call("/api/v1/network/paths?snapshotId=" + overview.SnapshotID + "&cluster=" + clusterID + "&node=" + source.UID + "&sort=upBps&order=desc&limit=1&cursor=" + url.QueryEscape(*firstPage.NextCursor))
	require.Equal(t, http.StatusOK, secondPageResponse.Code, secondPageResponse.Body.String())
	var secondPage struct {
		SnapshotID string            `json:"snapshotId"`
		Items      []pathhealth.Path `json:"items"`
		Total      int               `json:"total"`
	}
	require.NoError(t, json.Unmarshal(secondPageResponse.Body.Bytes(), &secondPage))
	require.Equal(t, overview.SnapshotID, secondPage.SnapshotID)
	require.Equal(t, 2, secondPage.Total)
	require.Len(t, secondPage.Items, 1)
	require.Equal(t, probeOnlyPath.PathID, secondPage.Items[0].PathID)

	// The console polls a new snapshot while it stays on its page: the cursor holds there too, past the end as well.
	nextOverviewResponse := call("/api/v1/network/overview?cluster=" + clusterID + "&node=" + source.UID)
	require.Equal(t, http.StatusOK, nextOverviewResponse.Code, nextOverviewResponse.Body.String())
	var nextOverview networkOverviewResponse
	require.NoError(t, json.Unmarshal(nextOverviewResponse.Body.Bytes(), &nextOverview))
	require.NotEqual(t, overview.SnapshotID, nextOverview.SnapshotID)
	query := networkPathQuery{Sort: "upBps", Order: "desc", Limit: 1}
	for offset, items := range map[int]int{1: 1, 200: 0} {
		encoded, err := json.Marshal(networkCursor{Scope: networkCursorScope(query), Offset: offset})
		require.NoError(t, err)
		response := call("/api/v1/network/paths?snapshotId=" + nextOverview.SnapshotID + "&cluster=" + clusterID + "&node=" + source.UID + "&sort=upBps&order=desc&limit=1&cursor=" + base64.RawURLEncoding.EncodeToString(encoded))
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		var page struct {
			Items []pathhealth.Path `json:"items"`
		}
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &page))
		require.Len(t, page.Items, items)
	}

	samplesResponse := call("/api/v1/network/paths/" + zeroBusinessPath.PathID + "/samples?snapshotId=" + overview.SnapshotID)
	require.Equal(t, http.StatusOK, samplesResponse.Code, samplesResponse.Body.String())
	var samples struct {
		SnapshotID string `json:"snapshotId"`
	}
	require.NoError(t, json.Unmarshal(samplesResponse.Body.Bytes(), &samples))
	require.Equal(t, overview.SnapshotID, samples.SnapshotID)

	mismatchedScope := call("/api/v1/network/paths?snapshotId=" + overview.SnapshotID + "&cluster=" + clusterID)
	require.Equal(t, http.StatusBadRequest, mismatchedScope.Code)
}
