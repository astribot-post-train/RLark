package kubernetes

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"k8s.io/client-go/rest"

	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm/component"
	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm/types"
)

// NewStockDataPlane upgrades a data plane of the upstream components. With check, the upgrade runs inside the member
// cluster and every write asks check first.
func NewStockDataPlane(cfg *types.DeployConfig, check func(context.Context) error) (*Upgrader, error) {
	if cfg.Plane != types.PlaneData || cfg.Kubernetes == nil {
		return nil, fmt.Errorf("stock upgrade requires a Kubernetes data-plane DeployConfig")
	}
	if check == nil {
		return newUpgrader(cfg, component.StockDataPlaneComponents)
	}
	config, err := rest.InClusterConfig()
	if err != nil {
		return nil, fmt.Errorf("load locked member kubeconfig: %w", err)
	}
	config.Timeout = 15 * time.Second
	config.Wrap(func(next http.RoundTripper) http.RoundTripper {
		return upgradeWriteTransport{next: next, check: check}
	})
	return newUpgraderForConfig(config, "", component.StockDataPlaneComponents)
}

// upgradeWriteTransport fences writes: the member's upgrade Lease may be lost at any time.
type upgradeWriteTransport struct {
	next  http.RoundTripper
	check func(context.Context) error
}

func (t upgradeWriteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	switch req.Method {
	case http.MethodGet, http.MethodHead:
	default:
		if err := t.check(req.Context()); err != nil {
			return nil, fmt.Errorf("stock upgrade write fenced: %w", err)
		}
	}
	return t.next.RoundTrip(req)
}
