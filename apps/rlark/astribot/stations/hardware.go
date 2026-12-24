package stations

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"
)

// No PromQL, upstream path or target address is supplied by a caller. The host expressions take the label selector of
// the series they read.
func hostTemperature(selector string) string {
	return "max without(zone,type)(node_thermal_zone_temp{" + selector + `,type="x86_pkg_temp"})`
}

func hostCPU(selector string) string {
	return "100*(1-avg without(cpu,mode)(rate(node_cpu_seconds_total{" + selector + `,mode="idle"}[1m])))`
}

func hostMemory(selector string) string {
	return "100*(1-node_memory_MemAvailable_bytes{" + selector + "}/node_memory_MemTotal_bytes{" + selector + "})"
}

func hostSystemDisk(selector string) string {
	const root = `,mountpoint="/"}`
	return "100*(1-node_filesystem_free_bytes{" + selector + root + "/node_filesystem_size_bytes{" + selector + root + ")"
}

const everyHost = `job="hardware"`

// hardwareQuery is every field of every host's reading. Its sample is the last actual scrape timestamp, not the
// instant query's evaluation time.
var hardwareQuery = `
label_replace(timestamp(up{job="hardware"}) and (up{job="hardware"} == 1),"field","sample","","")
or label_replace(clamp(100*(1-rate(node_cpu_seconds_total{job="hardware",mode="idle"}[1m])),0,100),"field","core","","")
or label_replace(` + hostTemperature(everyHost) + `,"field","temperature","","")
or label_replace(` + hostCPU(everyHost) + `,"field","cpu","","")
or label_replace(` + hostMemory(everyHost) + `,"field","memory","","")
or label_replace(` + hostSystemDisk(everyHost) + `,"field","systemDisk","","")
`

type hardwareReading struct {
	Member      string          `json:"member_uid"`
	Management  string          `json:"management_uid"`
	Observed    float64         `json:"observed_at"`
	Temperature *float64        `json:"temperature"`
	Cores       map[int]float64 `json:"cores,omitempty"`
	CPU         *float64        `json:"cpu"`
	Memory      *float64        `json:"memory"`
	Disk        *float64        `json:"systemDisk"`
}

type instantVector struct {
	Status string
	Data   struct {
		ResultType string
		Result     []struct {
			Metric map[string]string
			Value  []json.RawMessage
		}
	}
}

// hardwareIdentity is one instance of a node: joined again, the node has another UID, and the old identity's series
// stay beside its own until they go stale.
type hardwareIdentity struct{ node, member, management string }

// hardwareSeriesKey is one value of a reading; core is 0 for every field but "core".
type hardwareSeriesKey struct {
	hardwareIdentity
	field string
	core  int
}

// seriesKeyOf reads a series' labels; not ok when its CPU number is none.
func seriesKeyOf(labels map[string]string) (key hardwareSeriesKey, ok bool) {
	key.hardwareIdentity = hardwareIdentity{labels["node"], labels["member_uid"], labels["management_uid"]}
	key.field = labels["field"]
	if key.field != "core" {
		return key, true
	}
	core, err := strconv.Atoi(labels["cpu"])
	key.core = core
	return key, err == nil && core >= 0 && core <= 4095 && strconv.Itoa(core) == labels["cpu"]
}

// hardwareReadings is the newest fresh reading of each allowed node.
func hardwareReadings(data []byte, allowed map[string]bool, now time.Time) (map[string]*hardwareReading, error) {
	var result instantVector
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, fmt.Errorf("decode hardware vector: %w", err)
	}
	if result.Status != "success" || result.Data.ResultType != "vector" {
		return nil, fmt.Errorf("invalid hardware vector")
	}
	readings := map[hardwareIdentity]*hardwareReading{}
	seen := map[hardwareSeriesKey]bool{}
	for _, sample := range result.Data.Result {
		labels := sample.Metric
		if !allowed[labels["node"]] {
			continue
		}
		key, ok := seriesKeyOf(labels)
		of := key.hardwareIdentity
		if len(sample.Value) != 2 || of.member == "" || of.management == "" {
			return nil, fmt.Errorf("incomplete sample")
		}
		if !ok {
			continue
		}
		if seen[key] {
			return nil, fmt.Errorf("ambiguous sample")
		}
		seen[key] = true
		var text string
		if err := json.Unmarshal(sample.Value[1], &text); err != nil {
			return nil, fmt.Errorf("decode hardware value: %w", err)
		}
		value, err := strconv.ParseFloat(text, 64)
		if err != nil || !validHardwareValue(key.field, value) {
			continue
		}
		if readings[of] == nil {
			readings[of] = &hardwareReading{Member: of.member, Management: of.management, Cores: map[int]float64{}}
		}
		readings[of].set(key, value)
	}
	return newestFreshReadings(readings, now), nil
}

// validHardwareValue says whether v is one the field can have; NaN never is.
func validHardwareValue(field string, v float64) bool {
	switch field {
	case "sample": // a time, in Unix seconds
		return v >= 0 && !math.IsInf(v, 1)
	case "temperature":
		return v >= 0 && v <= 150
	}
	return v >= 0 && v <= 100
}

func (reading *hardwareReading) set(key hardwareSeriesKey, value float64) {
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
func newestFreshReadings(readings map[hardwareIdentity]*hardwareReading, now time.Time) map[string]*hardwareReading {
	newest := map[string]*hardwareReading{}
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
