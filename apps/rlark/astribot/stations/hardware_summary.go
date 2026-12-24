package stations

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/sync/errgroup"
	"k8s.io/apimachinery/pkg/util/validation"
)

// HardwareRoutes reads the host hardware of member Nodes from the Prometheus of their cluster's hardware Addon.
type HardwareRoutes struct{ MemberNodes }

// Register mounts the hardware routes behind the operator guard; each checks further who asks.
func (r HardwareRoutes) Register(nodes gin.IRouter, requireOperator gin.HandlerFunc) {
	nodes.GET("/:name/hardware-history", requireOperator, r.hardwareHistory)
	nodes.GET("/:name/hardware-summary", requireOperator, r.hardwareSummary)
}

// hardwareSummary answers GET …/nodes/{name}/hardware-summary?namespace=[&peers=a,b]: the newest reading of the node
// and of the peers that can be read.
func (r HardwareRoutes) hardwareSummary(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !mayReadHardwareSummary(c) {
		r.RespondError(c, http.StatusForbidden, Forbidden, "hardware reader required")
		return
	}
	names, problem := hardwareScope(c)
	if problem != "" {
		r.RespondError(c, http.StatusBadRequest, InvalidQuery, problem)
		return
	}
	agent, ok := r.robotCluster(c)
	if !ok {
		return
	}
	for _, peer := range names[1:] {
		if !r.AuthorizeNode(c, c.Query("namespace"), peer) {
			return
		}
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()
	nodes, err := r.currentHardware(ctx, agent, names)
	if err != nil {
		r.RespondError(c, http.StatusServiceUnavailable, UpstreamUnavailable, "hardware samples unavailable")
		return
	}
	c.JSON(http.StatusOK, gin.H{"nodes": nodes})
}

// mayReadHardwareSummary reads the keys the Gateway's verified JWT and service-account middleware set.
func mayReadHardwareSummary(c *gin.Context) bool {
	switch c.GetString("auth.role") {
	case "admin":
		return true
	case "operator":
		return c.GetString("auth.subject") == "service-account:fleet-dashboard"
	}
	return false
}

// hardwareScope is the asked node and its peers, or what is wrong with the request. No other query is taken.
func hardwareScope(c *gin.Context) (names []string, problem string) {
	query := c.Request.URL.Query()
	names = []string{c.Param("name")}
	if peers := query.Get("peers"); peers != "" {
		names = append(names, strings.Split(peers, ",")...)
	}
	if !onceEach(query, "namespace", "peers") || len(names) > 100 || len(validation.IsDNS1123Label(query.Get("namespace"))) != 0 {
		return nil, "invalid hardware scope"
	}
	seen := map[string]bool{}
	for _, name := range names {
		if len(validation.IsDNS1123Subdomain(name)) != 0 || seen[name] {
			return nil, "invalid node list"
		}
		seen[name] = true
	}
	return names, ""
}

// onceEach says whether the query has no key but these, and none of them twice.
func onceEach(query url.Values, keys ...string) bool {
	for key, values := range query {
		if len(values) != 1 || !slices.Contains(keys, key) {
			return false
		}
	}
	return true
}

// currentHardware reads the named nodes' samples and keeps those of the Node that has the name now: never a previous
// machine's after a same-name replacement. Fleet compares the management and member UIDs to its own directory as well.
// A peer whose Node cannot be read is left out; it does not take the samples of the asked node, names[0], with it.
func (r HardwareRoutes) currentHardware(ctx context.Context, agent string, names []string) (map[string]*hardwareReading, error) {
	// Per-CPU labels push even 41 twenty-thread hosts past 256 KiB.
	params := url.Values{"query": {hardwareQuery}}
	samples, err := queryHardware[hardwareSample](ctx, r.ReadMember, agent, "query", params, 2<<20)
	if err != nil {
		return nil, err
	}
	allowed := make(map[string]bool, len(names))
	for _, name := range names {
		allowed[name] = true
	}
	readings, err := hardwareReadings(samples, allowed, time.Now())
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	current := map[string]*hardwareReading{}
	var group errgroup.Group
	group.SetLimit(16)
	for name, reading := range readings {
		group.Go(func() error {
			node, status, err := r.ReadMember.NodeMetadata(ctx, agent, name)
			if status == 0 && name == names[0] {
				return err
			}
			if err == nil && string(node.UID) == reading.Member {
				mu.Lock()
				defer mu.Unlock()
				current[name] = reading
			}
			return nil
		})
	}
	return current, group.Wait()
}
