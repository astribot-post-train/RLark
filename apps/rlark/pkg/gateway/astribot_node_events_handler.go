package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/watch"

	rlarkiov1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

// nodeEventsHeartbeat keeps an idle stream's connection known to be alive.
const nodeEventsHeartbeat = 15 * time.Second

// handleNodeEvents answers GET /api/v1/station/node-events, one JSON document {"type": ADDED | MODIFIED | DELETED,
// "node"} a line: first every Node as it is, then each change, until the client goes or a cluster's watch ends (the
// client begins anew). A heartbeat of the node's or a new measure of its storage is no change. An empty line is the
// stream's own heartbeat.
func (g *Gateway) handleNodeEvents(c *gin.Context) {
	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()
	clusters, err := g.registeredClusters(ctx)
	if err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	events, ended, err := g.watchNodes(ctx, clusters)
	if err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	c.Header("Content-Type", "application/x-ndjson")
	c.Header("Cache-Control", "no-store")
	c.Header("X-Accel-Buffering", "no") // the console's nginx passes each line on as it comes
	c.Status(http.StatusOK)
	c.Writer.Flush()
	heartbeat := time.NewTicker(nodeEventsHeartbeat)
	defer heartbeat.Stop()
	told := map[types.UID]string{}
	for {
		var line []byte
		select {
		case <-ctx.Done():
			return
		case <-ended:
			return
		case <-heartbeat.C:
		case event := <-events:
			node, ok := event.Object.(*rlarkiov1alpha1.Node)
			if !ok { // the watch's own error: the client begins anew
				return
			}
			if line = nodeEventLine(told, event.Type, node); line == nil {
				continue
			}
		}
		if _, err := c.Writer.Write(append(line, '\n')); err != nil {
			return
		}
		c.Writer.Flush()
	}
}

// nodeEventLine is the event as the client reads it, nil when what it was last told of the Node is still so.
func nodeEventLine(told map[types.UID]string, kind watch.EventType, node *rlarkiov1alpha1.Node) []byte {
	node = node.DeepCopy()
	node.ManagedFields = nil
	content := nodeContent(node)
	if kind == watch.Modified && told[node.UID] == content {
		return nil
	}
	told[node.UID] = content
	line, _ := json.Marshal(gin.H{"type": kind, "node": node})
	return line
}

// watchNodes merges the Node watches of the clusters until ctx is done; ended tells when one of them ends by itself.
func (g *Gateway) watchNodes(ctx context.Context, clusters []rlarkiov1alpha1.Cluster) (<-chan watch.Event, <-chan struct{}, error) {
	events := make(chan watch.Event)
	ended := make(chan struct{}, len(clusters))
	for namespace := range uniqueClusterNamespaces(ctx, clusters) {
		watcher, err := g.kubeClient.RlinfV1alpha1().Nodes(namespace).Watch(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, nil, err
		}
		context.AfterFunc(ctx, watcher.Stop)
		go func() {
			defer func() { ended <- struct{}{} }()
			for event := range watcher.ResultChan() {
				select {
				case events <- event:
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	return events, ended, nil
}

// nodeContent is the Node without what changes by itself.
func nodeContent(node *rlarkiov1alpha1.Node) string {
	still := node.DeepCopy()
	still.ResourceVersion, still.Status.LastHeartbeatTime, still.Status.Storage = "", nil, nil
	content, _ := json.Marshal(still)
	return string(content)
}
