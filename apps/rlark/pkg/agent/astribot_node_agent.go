package agent

import (
	"context"
	"fmt"
	"time"

	"k8s.io/client-go/tools/cache"

	"github.com/rlinf/rlark/apps/rlark/astribot/inuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
)

// firstSyncTimeout is how long the node agent's first watches may take, as
// long as a controller's may in the cluster agent (controller-runtime's CacheSyncTimeout).
const firstSyncTimeout = 2 * time.Minute

// waitForFirstSync waits for the node agent's first watches, which then says it has them. A node agent whose
// first watches do not sync is not left waiting with its tunnel up: it ends, and its DaemonSet starts it anew.
func (n *nodeAgent) waitForFirstSync(ctx context.Context, informers []cache.SharedIndexInformer) error {
	syncContext, stopWaiting := context.WithTimeout(ctx, firstSyncTimeout)
	defer stopWaiting()
	if err := waitForCacheSync(syncContext, informers); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("the first watches of the management plane did not sync in %s", firstSyncTimeout)
	}
	n.a.ready.set(partNodeWatches, true)
	return nil
}

// startAstribot returns the group the node agent's parts run in: the node agent is all of them, and when one stops,
// the others are stopped and the agent ends. Our part is the machine's in-use directory, reported on its Kubernetes
// Node for what decides in the cluster (updates of per-node Tasks that wait for an idle node). The host's /run is
// the DaemonSet's mount.
func (n *nodeAgent) startAstribot(ctx context.Context) (*together, context.Context) {
	parts, ctx := newTogether(ctx)
	if n.a.localKubeClient != nil {
		reporter := &inuse.Reporter{Directory: nodeagent.HostRun + "/rlark/in-use", NodeName: n.a.config.NodeName, Nodes: n.a.localKubeClient.CoreV1().Nodes(), Interval: inuse.Interval}
		parts.Go(func() error { return reporter.Run(ctx) })
	}
	return parts, ctx
}
