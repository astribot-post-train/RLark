package stations

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k8s.io/apimachinery/pkg/util/validation"
)

func validHardwareValue(field string, v float64) bool {
	if field == "temperature" {
		return v >= 0 && v <= 150
	}
	return v >= 0 && v <= 100
}

type hardwareSeries struct {
	Metric map[string]string
	Values [][]json.RawMessage
}

// Keep missing scrapes as gaps. A replacement, even with the same node name, starts a new trace.
func (r CameraRoutes) hardwareHistory(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if c.GetString("auth.role") != "admin" {
		r.RespondError(c, 403, Forbidden, "administrator required")
		return
	}
	q, err := url.ParseQuery(c.Request.URL.RawQuery)
	name, ns := c.Param("name"), q.Get("namespace")
	metric := q.Get("metric")
	expr := map[string]string{"cpu": hostCpu, "memory": hostMemory, "systemDisk": hostSystemDisk, "temperature": hostTemperature}[metric]
	hours := map[string]int{"1": 1, "6": 6, "24": 24}[q.Get("hours")]
	if err != nil || len(q) != 3 || len(q["namespace"]) != 1 || len(q["metric"]) != 1 || len(q["hours"]) != 1 || hours == 0 || expr == "" || len(validation.IsDNS1123Label(ns)) != 0 || len(validation.IsDNS1123Subdomain(name)) != 0 {
		r.RespondError(c, 400, InvalidQuery, "expected namespace, metric and hours (1, 6 or 24)")
		return
	}
	agent, ok := r.robotCluster(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 4*time.Second)
	defer cancel()
	unavailable := func() { r.RespondError(c, 503, UpstreamUnavailable, "hardware history unavailable") }
	node, err := r.ReadMember(ctx, agent, "/api/v1/nodes/"+name)
	if err != nil {
		unavailable()
		return
	}
	var current struct{ Metadata struct{ Name, UID string } }
	err = json.NewDecoder(io.LimitReader(node.Body, 1<<20)).Decode(&current)
	_ = node.Body.Close()
	uid := current.Metadata.UID
	if err != nil || node.StatusCode != http.StatusOK || current.Metadata.Name != name || len(validation.IsDNS1123Subdomain(uid)) != 0 {
		unavailable()
		return
	}
	selector := fmt.Sprintf(`job="hardware",node=%q,member_uid=%q`, name, uid)
	expr = strings.ReplaceAll(expr, `job="hardware"`, selector) +
		" and on(instance,node,member_uid,management_uid) (up{" + selector + "} == 1)" +
		" and on(instance,node,member_uid,management_uid) (time()-timestamp(up{" + selector + "}) <= 45)"
	step := map[int]int64{1: 15, 6: 60, 24: 300}[hours]
	end := time.Now().Unix()
	start := end - int64(hours)*3600
	params := url.Values{"query": {expr}, "start": {fmt.Sprint(start)}, "end": {fmt.Sprint(end)}, "step": {fmt.Sprint(step)}}
	res, err := r.ReadMember(ctx, agent, "/api/v1/namespaces/rlark-system/services/http:hardware-prometheus:http/proxy/api/v1/query_range?"+params.Encode())
	if err != nil {
		unavailable()
		return
	}
	defer func() { _ = res.Body.Close() }()
	var matrix struct {
		Status string
		Data   struct {
			ResultType string
			Result     []hardwareSeries
		}
	}
	err = json.NewDecoder(io.LimitReader(res.Body, 128<<10)).Decode(&matrix)
	if err != nil || res.StatusCode != 200 || matrix.Status != "success" || matrix.Data.ResultType != "matrix" {
		unavailable()
		return
	}
	values := make([]*float64, (end-start)/step+1)
	// A management Node made again gives the same member a second series: together they are its trace.
	for _, series := range matrix.Data.Result {
		if series.Metric["node"] != name || series.Metric["member_uid"] != uid || series.Metric["management_uid"] == "" {
			unavailable()
			return
		}
		for _, p := range series.Values {
			var ts int64
			var raw string
			if len(p) != 2 || json.Unmarshal(p[0], &ts) != nil || json.Unmarshal(p[1], &raw) != nil || ts < start || ts > end || (ts-start)%step != 0 {
				unavailable()
				return
			}
			v, e := strconv.ParseFloat(raw, 64)
			if e == nil && !math.IsNaN(v) && validHardwareValue(metric, v) {
				values[(ts-start)/step] = &v
			}
		}
	}
	c.JSON(200, gin.H{"member_uid": uid, "start": start, "step": step, "values": values})
}
