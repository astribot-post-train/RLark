package hardware

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
)

// historySteps are the seconds between two values, by the hours looked back.
var historySteps = map[string]struct{ hours, step int64 }{"1": {1, 15}, "6": {6, 60}, "24": {24, 300}}

type historyRequest struct {
	node, metric string
	hours, step  int64
}

// parseHistory reads a request that has namespace, metric and hours once each, and nothing else.
func parseHistory(c *gin.Context) (historyRequest, bool) {
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil || !onceEach(query, "namespace", "metric", "hours") {
		return historyRequest{}, false
	}
	span, known := historySteps[query.Get("hours")]
	request := historyRequest{node: c.Param("name"), metric: query.Get("metric"), hours: span.hours, step: span.step}
	return request, known && hostMetrics[request.metric] != "" &&
		len(validation.IsDNS1123Label(query.Get("namespace"))) == 0 && len(validation.IsDNS1123Subdomain(request.node)) == 0
}

// hostTrace is a metric of one member Node over time. A missing scrape stays a gap (null). A replacement, even with
// the same node name, starts a new trace.
type hostTrace struct {
	MemberUID string     `json:"member_uid"`
	Start     int64      `json:"start"`
	Step      int64      `json:"step"`
	Values    []*float64 `json:"values"`
}

func (r Routes) history(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !r.IsAdmin(c) {
		r.RespondRefusal(c, refuse.New(http.StatusForbidden, "", "administrator required"))
		return
	}
	request, ok := parseHistory(c)
	if !ok {
		r.RespondRefusal(c, refuse.New(http.StatusBadRequest, refuse.InvalidQuery, "expected namespace, metric and hours (1, 6 or 24)"))
		return
	}
	agent, ok := r.RobotCluster(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 4*time.Second)
	defer cancel()
	trace, err := r.readTrace(ctx, agent, request)
	if err != nil {
		r.RespondRefusal(c, refuse.New(http.StatusServiceUnavailable, "", "hardware history unavailable"))
		return
	}
	c.JSON(http.StatusOK, trace)
}

type rangeSeries struct{ Values []seriesPoint }

// readTrace reads the trace of the member Node that has the name now.
func (r Routes) readTrace(ctx context.Context, agent string, request historyRequest) (*hostTrace, error) {
	node, _, err := r.ReadMember.NodeMetadata(ctx, agent, request.node)
	if err != nil {
		return nil, err
	}
	uid := string(node.UID)
	end := time.Now().Unix()
	start := end - request.hours*3600
	params := url.Values{"query": {traceQuery(request.metric, request.node, uid)},
		"start": {fmt.Sprint(start)}, "end": {fmt.Sprint(end)}, "step": {fmt.Sprint(request.step)}}
	matrix, err := queryPrometheus[rangeSeries](ctx, r.ReadMember, agent, "query_range", params, 128<<10)
	if err != nil {
		return nil, err
	}
	trace := &hostTrace{MemberUID: uid, Start: start, Step: request.step, Values: make([]*float64, (end-start)/request.step+1)}
	// A management Node made again gives the same member a second series: together they are its trace.
	for _, series := range matrix {
		trace.fill(request.metric, series.Values)
	}
	return trace, nil
}

// traceQuery is the metric of one member Node, only where its exporter had just been scraped.
func traceQuery(metric, node, uid string) string {
	scraped := hostMetrics[metric] + " and on(instance,node,member_uid,management_uid) (up{$host} == 1)" +
		" and on(instance,node,member_uid,management_uid) (time()-timestamp(up{$host}) <= 45)"
	return strings.ReplaceAll(scraped, "$host", fmt.Sprintf(`job="hardware",node=%q,member_uid=%q`, node, uid))
}

// fill puts a series' points at their steps; a value the metric cannot have stays a gap.
func (trace *hostTrace) fill(metric string, points []seriesPoint) {
	for _, point := range points {
		if value, valid := point.value(metric); valid {
			trace.Values[(int64(point.at)-trace.Start)/trace.Step] = &value
		}
	}
}
