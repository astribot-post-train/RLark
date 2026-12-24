package stations

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/sync/errgroup"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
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
		r.RespondRefusal(c, refuse.New(http.StatusForbidden, "", "hardware reader required"))
		return
	}
	names, problem := hardwareScope(c)
	if problem != "" {
		r.RespondRefusal(c, refuse.New(http.StatusBadRequest, refuse.InvalidQuery, problem))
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
		r.RespondRefusal(c, refuse.New(http.StatusServiceUnavailable, "", "hardware samples unavailable"))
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
	namespaces, peerLists := len(query["namespace"]), len(query["peers"])
	onceEach := namespaces == 1 && peerLists <= 1 && len(query) <= namespaces+peerLists
	if !onceEach || len(names) > 100 || len(validation.IsDNS1123Label(query.Get("namespace"))) != 0 {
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

// currentHardware reads the named nodes' samples and keeps those of the Node that has the name now: never a previous
// machine's after a same-name replacement. Fleet compares the management and member UIDs to its own directory as well.
// A peer whose Node cannot be read is left out; it does not take the samples of the asked node, names[0], with it.
func (r HardwareRoutes) currentHardware(ctx context.Context, agent string, names []string) (map[string]*hardwareReading, error) {
	var vector json.RawMessage
	// Per-CPU labels push even 41 twenty-thread hosts past 256 KiB.
	if err := r.ReadMember.queryHardware(ctx, agent, "query", url.Values{"query": {hardwareQuery}}, 2<<20, &vector); err != nil {
		return nil, err
	}
	allowed := make(map[string]bool, len(names))
	for _, name := range names {
		allowed[name] = true
	}
	readings, err := hardwareReadings(vector, allowed, time.Now())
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
