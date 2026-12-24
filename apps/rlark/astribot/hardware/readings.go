// Package hardware reads the hosts' load and temperature from the Prometheus of a cluster's hardware Addon.
package hardware

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
)

// hostMetrics are the metrics of one host each, as PromQL over the series $host selects. No PromQL, upstream path or
// target address is supplied by a caller.
var hostMetrics = map[string]string{
	"temperature": `max without(zone,type)(node_thermal_zone_temp{$host,type="x86_pkg_temp"})`,
	"cpu":         `100*(1-avg without(cpu,mode)(rate(node_cpu_seconds_total{$host,mode="idle"}[1m])))`,
	"memory":      `100*(1-node_memory_MemAvailable_bytes{$host}/node_memory_MemTotal_bytes{$host})`,
	"systemDisk":  `100*(1-node_filesystem_free_bytes{$host,mountpoint="/"}/node_filesystem_size_bytes{$host,mountpoint="/"})`,
}

// readingsQuery is every field of every host's reading. Its sample is the last actual scrape timestamp, not the
// instant query's evaluation time.
var readingsQuery = strings.ReplaceAll(`
label_replace(timestamp(up{$host}) and (up{$host} == 1),"field","sample","","")
or label_replace(clamp(100*(1-rate(node_cpu_seconds_total{$host,mode="idle"}[1m])),0,100),"field","core","","")
or label_replace(`+hostMetrics["temperature"]+`,"field","temperature","","")
or label_replace(`+hostMetrics["cpu"]+`,"field","cpu","","")
or label_replace(`+hostMetrics["memory"]+`,"field","memory","","")
or label_replace(`+hostMetrics["systemDisk"]+`,"field","systemDisk","","")
`, "$host", `job="hardware"`)

type hostReading struct {
	Member      string          `json:"member_uid"`
	Management  string          `json:"management_uid"`
	Observed    float64         `json:"observed_at"`
	Temperature *float64        `json:"temperature"`
	Cores       map[int]float64 `json:"cores,omitempty"`
	CPU         *float64        `json:"cpu"`
	Memory      *float64        `json:"memory"`
	Disk        *float64        `json:"systemDisk"`
}

// seriesSample is one series of an instant query's answer, with its value.
type seriesSample struct {
	Metric map[string]string
	Value  seriesPoint
}

// seriesPoint is a value of a series, in Prometheus's form: [time, "value"].
type seriesPoint struct {
	at   float64
	text string
}

func (point *seriesPoint) UnmarshalJSON(data []byte) error {
	return json.Unmarshal(data, &[]any{&point.at, &point.text})
}

// value is the point's when it is one the field can have; NaN never is.
func (point seriesPoint) value(field string) (float64, bool) {
	v, err := strconv.ParseFloat(point.text, 64)
	upper := 100.
	switch field {
	case "sample": // a time, in Unix seconds
		upper = math.MaxFloat64
	case "temperature":
		upper = 150
	}
	return v, err == nil && v >= 0 && v <= upper
}

// queryPrometheus asks an endpoint of the member's Prometheus, the hardware Addon's: "query" answers with samples,
// "query_range" with series, in at most limit bytes.
func queryPrometheus[T any](
	ctx context.Context, read stations.MemberReader, agent, endpoint string, params url.Values, limit int64,
) ([]T, error) {
	const api = "/api/v1/namespaces/rlark-system/services/http:hardware-prometheus:http/proxy/api/v1/"
	var answer struct {
		Data struct{ Result []T }
	}
	_, err := read.ReadObject(ctx, agent, api+endpoint+"?"+params.Encode(), limit, &answer)
	return answer.Data.Result, err
}

// nodeInstance is one instance of a node: joined again, the node has another UID, and the old identity's series
// stay beside its own until they go stale.
type nodeInstance struct{ node, member, management string }

// readingKey is one value of a reading; core is 0 for every field but "core".
type readingKey struct {
	nodeInstance
	field string
	core  int
}

// key is the value of a reading the sample gives; not ok is a core whose CPU has no number.
func (sample seriesSample) key() (key readingKey, ok bool) {
	labels := sample.Metric
	key.nodeInstance = nodeInstance{labels["node"], labels["member_uid"], labels["management_uid"]}
	key.field = labels["field"]
	if key.field != "core" {
		return key, true
	}
	core, err := strconv.Atoi(labels["cpu"])
	key.core = core
	return key, err == nil
}

// hostReadings is the newest fresh reading of each allowed node.
func hostReadings(samples []seriesSample, allowed map[string]bool, now time.Time) (map[string]*hostReading, error) {
	readings := map[nodeInstance]*hostReading{}
	seen := map[readingKey]bool{}
	for _, sample := range samples {
		if !allowed[sample.Metric["node"]] {
			continue
		}
		key, ok := sample.key()
		if !ok {
			continue
		}
		if seen[key] {
			return nil, errors.New("ambiguous sample")
		}
		seen[key] = true
		value, valid := sample.Value.value(key.field)
		if !valid {
			continue
		}
		of := key.nodeInstance
		if readings[of] == nil {
			readings[of] = &hostReading{Member: of.member, Management: of.management, Cores: map[int]float64{}}
		}
		readings[of].set(key, value)
	}
	return newestFreshReadings(readings, now), nil
}

func (reading *hostReading) set(key readingKey, value float64) {
	switch key.field {
	case "sample":
		reading.Observed = value
	case "temperature":
		reading.Temperature = &value
	case "core":
		reading.Cores[key.core] = value
	case "cpu":
		reading.CPU = &value
	case "memory":
		reading.Memory = &value
	case "systemDisk":
		reading.Disk = &value
	}
}

// newestFreshReadings keeps, of each node's instances, the one read last, unless that was over two minutes ago. The
// member's clock may be a few seconds ahead.
func newestFreshReadings(readings map[nodeInstance]*hostReading, now time.Time) map[string]*hostReading {
	newest := map[string]*hostReading{}
	for of, reading := range readings {
		age := float64(now.Unix()) - reading.Observed
		if age > 120 || age < -5 {
			continue
		}
		if latest := newest[of.node]; latest == nil || reading.Observed > latest.Observed {
			newest[of.node] = reading
		}
	}
	return newest
}
