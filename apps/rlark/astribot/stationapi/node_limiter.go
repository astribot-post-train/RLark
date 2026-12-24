package stationapi

import (
	"sync"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"golang.org/x/time/rate"
)

// NodeLimiter bounds the requests of each node. Its keys are server-verified cluster and Node UIDs, so it holds as many
// buckets as there are nodes.
type NodeLimiter struct {
	Rate  rate.Limit
	Burst int

	// buckets holds a *rate.Limiter for each node.
	buckets sync.Map
}

func (l *NodeLimiter) Allow(evidence stationidentity.Evidence, now time.Time) bool {
	bucket, _ := l.buckets.LoadOrStore(evidence.ClusterID+"\x00"+evidence.NodeUID, rate.NewLimiter(l.Rate, l.Burst))
	return bucket.(*rate.Limiter).AllowN(now, 1)
}
