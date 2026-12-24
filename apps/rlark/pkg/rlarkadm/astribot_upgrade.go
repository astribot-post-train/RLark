package rlarkadm

import (
	"context"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm/types"
	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm/upgrader/kubernetes"
)

// UpgradeStockDataPlane applies the standard Kubernetes component profile.
// It is selected by explicitly opted-in stock batch children.
func UpgradeStockDataPlane(ctx context.Context, cfg *types.DeployConfig, rollback bool, check func(context.Context) error) error {
	u, err := kubernetes.NewStockDataPlane(cfg, check)
	if err != nil {
		return err
	}
	log.GetLogger().Info("applying upgrade configuration", "plane", cfg.Plane, "mode", cfg.EnvMode(), "rollback", rollback)
	if rollback {
		return rollbackWith(ctx, u, cfg)
	}
	return upgradeWith(ctx, u, cfg)
}
