package stations

import (
	"context"
	"fmt"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHardwareScopeAndRecovery(t *testing.T) {
	now := time.Now().Unix()
	sample := func(field, value string) string {
		return fmt.Sprintf(`{"metric":{"node":"s1u-047","member_uid":"m","management_uid":"r","field":"%s"},"value":[0,"%s"]}`, field, value)
	}
	vector := func(samples ...string) string {
		return `{"status":"success","data":{"resultType":"vector","result":[` + strings.Join(samples, ",") + `]}}`
	}
	stamp := sample("sample", fmt.Sprint(now))
	cpu := sample("cpu", "42")
	body := vector(cpu, stamp)
	role := "operator"
	subject := "service-account:fleet-dashboard"
	member := "m"
	calls := 0
	routes := CameraRoutes{AuthorizeNode: func(c *gin.Context, ns, name string) bool {
		if name != "s1u-047" {
			c.AbortWithStatus(403)
			return false
		}
		return true
	},
		RespondError: func(c *gin.Context, status int, _ ErrorKind, _ string) { c.AbortWithStatus(status) },
		ReadMember: func(ctx context.Context, agent, path string) (*http.Response, error) {
			require.Equal(t, "robot-s1u-01", agent)
			calls++
			response := body
			if path == "/api/v1/nodes/s1u-047" {
				response = `{"metadata":{"name":"s1u-047","uid":"` + member + `"}}`
			} else {
				require.Contains(t, path, "services/http:hardware-prometheus:http/proxy/api/v1/query?query=")
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(response))}, nil
		}}
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("auth.role", role); c.Set("auth.subject", subject) })
	routes.Register(router.Group("/nodes"), func(c *gin.Context) { c.Next() })
	read := func(extra string, status int) string {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", "/nodes/s1u-047/hardware-summary?namespace=rlark-robot-s1u-01"+extra, nil))
		require.Equal(t, status, rec.Code)
		return rec.Body.String()
	}
	subject = "service-account:other"
	read("", 403)
	subject = "service-account:fleet-dashboard"
	read("&peers=other", 403)
	read("&query=up", 400)
	require.Zero(t, calls)
	require.Contains(t, read("", 200), `"cpu":42`)
	member = "replacement"
	require.JSONEq(t, `{"nodes":{}}`, read("", 200))
	member = "m"
	body = vector(stamp, cpu, cpu)
	read("", 503)
	body = vector(cpu)
	require.JSONEq(t, `{"nodes":{}}`, read("", 200))
	body = vector(sample("sample", fmt.Sprint(now-130)), cpu)
	require.JSONEq(t, `{"nodes":{}}`, read("", 200))
	body = vector(stamp, sample("cpu", "NaN"))
	require.Contains(t, read("", 200), `"cpu":null`)
	body = vector(stamp, cpu)
	require.Contains(t, read("", 200), `"cpu":42`)
}

func TestHardwareScrapeTimestamp(t *testing.T) {
	// Comparisons replace sample timestamps with the evaluation time.
	require.Contains(t, hardwareQuery, `timestamp(up{job="hardware"}) and (up{job="hardware"} == 1)`)
	require.NotContains(t, hardwareQuery, `timestamp(up{job="hardware"} == 1)`)
}
