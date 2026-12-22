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
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/sync/errgroup"
	"k8s.io/apimachinery/pkg/util/validation"
)

// No PromQL, upstream path or target address is supplied by a caller.
// Use the last actual scrape timestamp, not the instant query evaluation time.
const hostTemperature = `max without(zone,type)(node_thermal_zone_temp{job="hardware",type="x86_pkg_temp"})`
const hostCpu = `100*(1-avg without(cpu,mode)(rate(node_cpu_seconds_total{job="hardware",mode="idle"}[1m])))`
const hostMemory = `100*(1-node_memory_MemAvailable_bytes{job="hardware"}/node_memory_MemTotal_bytes{job="hardware"})`
const hostSystemDisk = `100*(1-node_filesystem_free_bytes{job="hardware",mountpoint="/"}/node_filesystem_size_bytes{job="hardware",mountpoint="/"})`
const hardwareQuery = `
label_replace(timestamp(up{job="hardware"}) and (up{job="hardware"} == 1),"field","sample","","")
or label_replace(clamp(100*(1-rate(node_cpu_seconds_total{job="hardware",mode="idle"}[1m])),0,100),"field","core","","")
or label_replace(` + hostTemperature + `,"field","temperature","","")
or label_replace(` + hostCpu + `,"field","cpu","","")
or label_replace(` + hostMemory + `,"field","memory","","")
or label_replace(` + hostSystemDisk + `,"field","systemDisk","","")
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

func hardwareReadings(data []byte, allowed map[string]bool, now time.Time) (map[string]*hardwareReading, error) {
	var result instantVector
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, fmt.Errorf("decode hardware vector: %w", err)
	}
	if result.Status != "success" || result.Data.ResultType != "vector" {
		return nil, fmt.Errorf("invalid hardware vector")
	}
	// A node joined again under a new UID has the old identity's series beside its own until they go stale.
	type identity struct{ node, member, management string }
	readings := map[identity]*hardwareReading{}
	seen := map[string]bool{}
	for _, sample := range result.Data.Result {
		m := sample.Metric
		node, field := m["node"], m["field"]
		if !allowed[node] {
			continue
		}
		if len(sample.Value) != 2 || m["member_uid"] == "" || m["management_uid"] == "" {
			return nil, fmt.Errorf("incomplete sample")
		}
		of := identity{node, m["member_uid"], m["management_uid"]}
		row := readings[of]
		if row == nil {
			row = &hardwareReading{Member: of.member, Management: of.management}
			readings[of] = row
		}
		key := strings.Join([]string{node, of.member, of.management, field}, "/")
		core := 0
		if field == "core" {
			id, err := strconv.Atoi(m["cpu"])
			if err != nil || id < 0 || id > 4095 || strconv.Itoa(id) != m["cpu"] {
				continue
			}
			core = id
			key += "/" + m["cpu"]
		}
		if seen[key] {
			return nil, fmt.Errorf("ambiguous sample")
		}
		seen[key] = true
		var raw string
		if err := json.Unmarshal(sample.Value[1], &raw); err != nil {
			return nil, fmt.Errorf("decode hardware value: %w", err)
		}
		value, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
			continue
		}
		if field != "sample" && !validHardwareValue(field, value) {
			continue
		}
		switch field {
		case "sample":
			row.Observed = value
		case "temperature":
			row.Temperature = &value
		case "core":
			if row.Cores == nil {
				row.Cores = make(map[int]float64)
			}
			row.Cores[core] = value
		case "cpu":
			row.CPU = &value
		case "memory":
			row.Memory = &value
		case "systemDisk":
			row.Disk = &value
		}
	}
	rows := map[string]*hardwareReading{}
	for of, row := range readings {
		age := float64(now.Unix()) - row.Observed
		if row.Observed == 0 || age > 120 || age < -5 {
			continue
		}
		if latest := rows[of.node]; latest == nil || row.Observed > latest.Observed {
			rows[of.node] = row
		}
	}
	return rows, nil
}

func (r CameraRoutes) hardwareSummary(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	// These keys are set by Gateway's verified JWT and service-account middleware.
	if c.GetString("auth.role") != "admin" && (c.GetString("auth.role") != "operator" || c.GetString("auth.subject") != "service-account:fleet-dashboard") {
		r.RespondError(c, 403, Forbidden, "hardware reader required")
		return
	}
	q := c.Request.URL.Query()
	namespace := c.Query("namespace")
	names := []string{c.Param("name")}
	if peers := q.Get("peers"); peers != "" {
		names = append(names, strings.Split(peers, ",")...)
	}
	if len(q["namespace"]) != 1 || len(q["peers"]) > 1 || len(q) > 1+len(q["peers"]) || len(validation.IsDNS1123Label(namespace)) != 0 || len(names) > 100 {
		r.RespondError(c, 400, InvalidQuery, "invalid hardware scope")
		return
	}
	allowed := map[string]bool{}
	for _, name := range names {
		if len(validation.IsDNS1123Subdomain(name)) != 0 || allowed[name] {
			r.RespondError(c, 400, InvalidQuery, "invalid node list")
			return
		}
		allowed[name] = true
	}
	agent, ok := r.robotCluster(c)
	if !ok {
		return
	}
	for _, name := range names[1:] {
		if !r.AuthorizeNode(c, namespace, name) {
			return
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()
	path := "/api/v1/namespaces/rlark-system/services/http:hardware-prometheus:http/proxy/api/v1/query?" + url.Values{"query": {hardwareQuery}}.Encode()
	unavailable := func() { r.RespondError(c, 503, UpstreamUnavailable, "hardware samples unavailable") }
	response, err := r.ReadMember(ctx, agent, path)
	if err != nil {
		unavailable()
		return
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		unavailable()
		return
	}
	// Per-CPU labels push even 41 twenty-thread hosts past 256 KiB.
	const limit = 2 << 20
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil || len(data) > limit {
		unavailable()
		return
	}
	rows, err := hardwareReadings(data, allowed, time.Now())
	if err != nil {
		unavailable()
		return
	}
	// Never return a previous machine's samples after a same-name replacement.
	// Fleet independently compares the management and member UIDs to its current directory.
	var mu sync.Mutex
	current := map[string]*hardwareReading{}
	var group errgroup.Group
	group.SetLimit(16)
	for name, row := range rows {
		group.Go(func() error {
			answer, err := r.ReadMember(ctx, agent, "/api/v1/nodes/"+name)
			if err != nil {
				// A peer that cannot be read is left out; it does not take the asked robot's samples with it.
				if name == names[0] {
					return err
				}
				return nil
			}
			defer func() { _ = answer.Body.Close() }()
			var node struct{ Metadata struct{ Name, UID string } }
			decodeErr := json.NewDecoder(io.LimitReader(answer.Body, 1<<20)).Decode(&node)
			if decodeErr == nil && answer.StatusCode == 200 && node.Metadata.Name == name && node.Metadata.UID == row.Member {
				mu.Lock()
				defer mu.Unlock()
				current[name] = row
			}
			return nil
		})
	}
	if group.Wait() != nil {
		unavailable()
		return
	}
	c.JSON(200, gin.H{"nodes": current})
}
