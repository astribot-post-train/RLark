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

// handleNodeEvents answers GET /api/v1/station/node-events: the Nodes the Node
// list shows, one JSON document {"type": ADDED | MODIFIED | DELETED, "node"}
// a line, each the moment it changes: first every Node as it is, then its
// changes, until the client goes or a cluster's watch ends (the client begins
// anew). A heartbeat of the node's or a new measure of its storage is no
// change. An empty line is the stream's own heartbeat.
func (g *Gateway) handleNodeEvents(c *gin.Context) {
	ctx, cancel := context.WithCancel(c.Request.Context())
	defer cancel()
	clusters, err := g.kubeClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	events := make(chan watch.Event)
	ended := make(chan struct{}, len(clusters.Items))
	for namespace := range uniqueClusterNamespaces(ctx, clusters.Items) {
		watcher, err := g.kubeClient.RlinfV1alpha1().Nodes(namespace).Watch(ctx, metav1.ListOptions{})
		if err != nil {
			respondKubeError(c, err.Error(), err)
			return
		}
		defer watcher.Stop()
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
	c.Header("Content-Type", "application/x-ndjson")
	c.Header("Cache-Control", "no-store")
	c.Header("X-Accel-Buffering", "no") // the console's nginx passes each line on as it comes
	c.Status(http.StatusOK)
	c.Writer.Flush()
	heartbeat := time.NewTicker(nodeEventsHeartbeat)
	defer heartbeat.Stop()
	encoder := json.NewEncoder(c.Writer)
	told := map[types.UID]string{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ended:
			return
		case <-heartbeat.C:
			_, err = c.Writer.Write([]byte("\n"))
		case event := <-events:
			node, ok := event.Object.(*rlarkiov1alpha1.Node)
			if !ok { // the watch's own error: the client begins anew
				return
			}
			node = node.DeepCopy()
			node.ManagedFields = nil
			content := nodeContent(node)
			if event.Type == watch.Modified && told[node.UID] == content {
				continue
			}
			told[node.UID] = content
			err = encoder.Encode(gin.H{"type": event.Type, "node": node})
		}
		if err != nil {
			return
		}
		c.Writer.Flush()
	}
}

// nodeContent is the Node without what changes by itself.
func nodeContent(node *rlarkiov1alpha1.Node) string {
	still := node.DeepCopy()
	still.ResourceVersion, still.Status.LastHeartbeatTime, still.Status.Storage = "", nil, nil
	content, _ := json.Marshal(still)
	return string(content)
}
