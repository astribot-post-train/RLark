package rlarkadm

import (
	"context"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm/types"
	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm/upgrader/kubernetes"
)

// UpgradeStockDataPlane applies the standard Kubernetes component profile to the member cluster it runs in, for a stock
// batch child that holds the member's Lease.
func UpgradeStockDataPlane(ctx context.Context, cfg *types.DeployConfig, rollback bool, check func(context.Context) error) error {
	u, err := kubernetes.NewStockDataPlane(check)
	if err != nil {
		return err
	}
	log.GetLogger().Info("applying upgrade configuration", "plane", cfg.Plane, "mode", cfg.EnvMode(), "rollback", rollback)
	if rollback {
		return rollbackWith(ctx, u, cfg)
	}
	return upgradeWith(ctx, u, cfg)
}
