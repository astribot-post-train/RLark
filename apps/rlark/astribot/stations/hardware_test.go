package stations

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/stretchr/testify/require"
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
	routes := HardwareRoutes{MemberNodes{AuthorizeNode: func(c *gin.Context, ns, name string) bool {
		if name != "s1u-047" {
			c.AbortWithStatus(403)
			return false
		}
		return true
	},
		RespondRefusal: func(c *gin.Context, refused *refuse.Refusal) { c.AbortWithStatus(refused.Status) },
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
		}}}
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

func TestHostThermalAndLogicalCPUs(t *testing.T) {
	now := time.Now()
	rows, err := hardwareReadings([]byte(fmt.Sprintf(`{"status":"success","data":{"resultType":"vector","result":[
 {"metric":{"member_uid":"m","management_uid":"g","node":"r","field":"sample"},"value":[1,"%d"]},
 {"metric":{"member_uid":"m","management_uid":"g","node":"r","field":"temperature"},"value":[1,"104.1"]},
 {"metric":{"member_uid":"m","management_uid":"g","node":"r","field":"core","cpu":"2"},"value":[1,"0"]},
 {"metric":{"member_uid":"m","management_uid":"g","node":"r","field":"core","cpu":"10"},"value":[1,"75.5"]},
 {"metric":{"member_uid":"m","management_uid":"g","node":"r","field":"core","cpu":"bad"},"value":[1,"45"]}
 ]}}`, now.Unix())), map[string]bool{"r": true}, now)
	require.NoError(t, err)
	require.Equal(t, 104.1, *rows["r"].Temperature)
	require.Equal(t, map[int]float64{2: 0, 10: 75.5}, rows["r"].Cores)
}

func TestHostHistoryScopeAndGaps(t *testing.T) {
	role, member := "operator", "m"
	reads, recreated := 0, ""
	routes := HardwareRoutes{MemberNodes{AuthorizeNode: func(c *gin.Context, ns, name string) bool { return name == "r" },
		RespondRefusal: func(c *gin.Context, refused *refuse.Refusal) { c.AbortWithStatus(refused.Status) },
		ReadMember: func(ctx context.Context, agent, path string) (*http.Response, error) {
			reads++
			body := `{"metadata":{"name":"r","uid":"m"}}`
			if path != "/api/v1/nodes/r" {
				u, err := url.Parse(path)
				require.NoError(t, err)
				require.Contains(t, u.Path, "/api/v1/query_range")
				q := u.Query()
				require.Contains(t, q.Get("query"), `node="r",member_uid="m"`)
				require.Equal(t, "300", q.Get("step"))
				body = fmt.Sprintf(`{"status":"success","data":{"resultType":"matrix","result":[{"metric":{"member_uid":"%s","management_uid":"g","node":"r"},"values":[[%s,"0"],[%s,"75.3"]]}SECOND]}}`, member, q.Get("start"), q.Get("end"))
				start, err := strconv.ParseInt(q.Get("start"), 10, 64)
				require.NoError(t, err)
				body = strings.Replace(body, "SECOND", strings.Replace(recreated, "%d", fmt.Sprint(start+300), 1), 1)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		}}}
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("auth.role", role) })
	routes.Register(router.Group("/nodes"), func(c *gin.Context) { c.Next() })
	read := func(query string, status int) string {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", "/nodes/r/hardware-history?namespace=rlark-a&"+query, nil))
		require.Equal(t, status, rec.Code)
		return rec.Body.String()
	}
	valid := "metric=temperature&hours=24"
	read(valid, 403)
	role = "admin"
	for _, q := range []string{valid + "&query=up", valid + "&hours=1", "metric=up&hours=1", "metric=cpu&hours=72"} {
		read(q, 400)
	}
	require.Zero(t, reads)
	member = "old"
	read(valid, 503)
	member = "m"
	body := read(valid, 200)
	require.Contains(t, body, `"values":[0,null,`)
	require.Contains(t, body, `,75.3]`)
	// The management Node was made again under another UID: the member's trace goes on in a second series.
	recreated = `,{"metric":{"member_uid":"m","management_uid":"g2","node":"r"},"values":[[%d,"50"]]}`
	require.Contains(t, read(valid, 200), `"values":[0,50,null,`)
}

func TestRejoinedNodeAndUnreadablePeerKeepTheOtherSamples(t *testing.T) {
	now := time.Now().Unix()
	samples := []string{}
	sample := func(node, member, field string, value int64) {
		samples = append(samples, fmt.Sprintf(`{"metric":{"node":"%s","member_uid":"%s","management_uid":"r","field":"%s"},"value":[0,"%d"]}`, node, member, field, value))
	}
	sample("a", "old", "sample", now-90)
	sample("a", "old", "cpu", 11)
	sample("a", "new", "sample", now)
	sample("a", "new", "cpu", 42)
	sample("b", "b-uid", "sample", now)
	unreadable := "b"
	routes := HardwareRoutes{MemberNodes{AuthorizeNode: func(*gin.Context, string, string) bool { return true },
		RespondRefusal: func(c *gin.Context, refused *refuse.Refusal) { c.AbortWithStatus(refused.Status) },
		ReadMember: func(_ context.Context, _, path string) (*http.Response, error) {
			body := `{"status":"success","data":{"resultType":"vector","result":[` + strings.Join(samples, ",") + `]}}`
			if name, ok := strings.CutPrefix(path, "/api/v1/nodes/"); ok {
				if name == unreadable {
					return nil, fmt.Errorf("fixture timeout")
				}
				body = `{"metadata":{"name":"a","uid":"new"}}`
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
		}}}
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("auth.role", "admin") })
	routes.Register(router.Group("/nodes"), func(c *gin.Context) { c.Next() })
	read := func() *httptest.ResponseRecorder {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest("GET", "/nodes/a/hardware-summary?namespace=rlark-robot-a&peers=b", nil))
		return response
	}
	response := read()
	require.Equal(t, 200, response.Code)
	require.Contains(t, response.Body.String(), `"cpu":42`)
	require.NotContains(t, response.Body.String(), `"b"`)
	unreadable = "a"
	require.Equal(t, 503, read().Code)
}
