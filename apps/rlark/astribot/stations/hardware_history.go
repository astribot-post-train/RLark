package stations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k8s.io/apimachinery/pkg/util/validation"
)

// hardwareMetrics are the expressions of the metrics that have a history.
var hardwareMetrics = map[string]string{"cpu": hostCpu, "memory": hostMemory, "systemDisk": hostSystemDisk, "temperature": hostTemperature}

// hardwareSteps are the seconds between two values, by the hours looked back.
var hardwareSteps = map[string]struct{ hours, step int64 }{"1": {1, 15}, "6": {6, 60}, "24": {24, 300}}

type hardwareHistoryRequest struct {
	node, metric string
	hours, step  int64
}

// parseHardwareHistory reads a request that has namespace, metric and hours once each, and nothing else.
func parseHardwareHistory(c *gin.Context) (hardwareHistoryRequest, bool) {
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil || len(query) != 3 || len(query["namespace"]) != 1 || len(query["metric"]) != 1 || len(query["hours"]) != 1 {
		return hardwareHistoryRequest{}, false
	}
	span, known := hardwareSteps[query.Get("hours")]
	request := hardwareHistoryRequest{node: c.Param("name"), metric: query.Get("metric"), hours: span.hours, step: span.step}
	return request, known && hardwareMetrics[request.metric] != "" &&
		len(validation.IsDNS1123Label(query.Get("namespace"))) == 0 && len(validation.IsDNS1123Subdomain(request.node)) == 0
}

// hardwareTrace is a metric of one member Node over time. A missing scrape stays a gap (null). A replacement, even with
// the same node name, starts a new trace.
type hardwareTrace struct {
	MemberUID string     `json:"member_uid"`
	Start     int64      `json:"start"`
	Step      int64      `json:"step"`
	Values    []*float64 `json:"values"`
}

func (r CameraRoutes) hardwareHistory(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if c.GetString("auth.role") != "admin" {
		r.RespondError(c, http.StatusForbidden, Forbidden, "administrator required")
		return
	}
	request, ok := parseHardwareHistory(c)
	if !ok {
		r.RespondError(c, http.StatusBadRequest, InvalidQuery, "expected namespace, metric and hours (1, 6 or 24)")
		return
	}
	agent, ok := r.robotCluster(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 4*time.Second)
	defer cancel()
	trace, err := r.readHardwareTrace(ctx, agent, request)
	if err != nil {
		r.RespondError(c, http.StatusServiceUnavailable, UpstreamUnavailable, "hardware history unavailable")
		return
	}
	c.JSON(http.StatusOK, trace)
}

type hardwareSeries struct {
	Metric map[string]string
	Values [][]json.RawMessage
}

// readHardwareTrace reads the trace of the member Node that has the name now.
func (r CameraRoutes) readHardwareTrace(ctx context.Context, agent string, request hardwareHistoryRequest) (*hardwareTrace, error) {
	node, _, err := r.ReadMember.nodeMetadata(ctx, agent, request.node)
	if err != nil {
		return nil, err
	}
	uid := string(node.UID)
	if len(validation.IsDNS1123Subdomain(uid)) != 0 {
		return nil, fmt.Errorf("invalid member UID %q", uid)
	}
	end := time.Now().Unix()
	start := end - request.hours*3600
	params := url.Values{"query": {hardwareTraceQuery(request.metric, request.node, uid)},
		"start": {fmt.Sprint(start)}, "end": {fmt.Sprint(end)}, "step": {fmt.Sprint(request.step)}}
	var matrix struct {
		Status string
		Data   struct {
			ResultType string
			Result     []hardwareSeries
		}
	}
	if err := r.ReadMember.queryHardware(ctx, agent, "query_range", params, 128<<10, &matrix); err != nil {
		return nil, err
	}
	if matrix.Status != "success" || matrix.Data.ResultType != "matrix" {
		return nil, errors.New("invalid hardware matrix")
	}
	trace := &hardwareTrace{MemberUID: uid, Start: start, Step: request.step, Values: make([]*float64, (end-start)/request.step+1)}
	// A management Node made again gives the same member a second series: together they are its trace.
	for _, series := range matrix.Data.Result {
		if series.Metric["node"] != request.node || series.Metric["member_uid"] != uid || series.Metric["management_uid"] == "" {
			return nil, errors.New("hardware series of another node")
		}
		if err := trace.fill(request.metric, series.Values); err != nil {
			return nil, err
		}
	}
	return trace, nil
}

// hardwareTraceQuery is the metric of one member Node, only where its exporter had just been scraped.
func hardwareTraceQuery(metric, node, uid string) string {
	selector := fmt.Sprintf(`job="hardware",node=%q,member_uid=%q`, node, uid)
	return strings.ReplaceAll(hardwareMetrics[metric], `job="hardware"`, selector) +
		" and on(instance,node,member_uid,management_uid) (up{" + selector + "} == 1)" +
		" and on(instance,node,member_uid,management_uid) (time()-timestamp(up{" + selector + "}) <= 45)"
}

// fill puts a series' points, each [time, "value"], at their steps; a value the metric cannot have stays a gap.
func (trace *hardwareTrace) fill(metric string, points [][]json.RawMessage) error {
	for _, point := range points {
		var at int64
		var text string
		if len(point) != 2 || json.Unmarshal(point[0], &at) != nil || json.Unmarshal(point[1], &text) != nil {
			return errors.New("invalid hardware point")
		}
		index := (at - trace.Start) / trace.Step
		if at < trace.Start || (at-trace.Start)%trace.Step != 0 || index >= int64(len(trace.Values)) {
			return errors.New("hardware point outside the steps asked for")
		}
		if value, err := strconv.ParseFloat(text, 64); err == nil && validHardwareValue(metric, value) {
			trace.Values[index] = &value
		}
	}
	return nil
}
