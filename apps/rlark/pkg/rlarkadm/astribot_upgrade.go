package rlarkadm

import (
	"context"
	"fmt"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm/types"
	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm/upgrader/kubernetes"
)

// UpgradeStockDataPlane applies the standard Kubernetes component profile.
// It is selected by explicitly opted-in stock batch children. A rollback skips
// the health pre-check: the unhealthy workloads are why it runs.
func UpgradeStockDataPlane(ctx context.Context, cfg *types.DeployConfig, rollback bool, check func(context.Context) error) error {
	u, err := kubernetes.NewStockDataPlane(cfg, check)
	if err != nil {
		return err
	}
	logger := log.GetLogger()
	logger.Info("applying upgrade configuration", "plane", cfg.Plane, "mode", cfg.EnvMode(), "rollback", rollback)

	if rollback {
		err = u.PreCheckForRollback(ctx, cfg)
	} else {
		err = u.PreCheck(ctx, cfg)
	}
	if err != nil {
		return fmt.Errorf("pre-check: %w", err)
	}
	if err := u.PreUpgrade(ctx, cfg); err != nil {
		return fmt.Errorf("pre-upgrade: %w", err)
	}
	if err := u.Upgrade(ctx, cfg); err != nil {
		return fmt.Errorf("upgrade: %w", err)
	}
	if err := u.PostUpgrade(ctx, cfg); err != nil {
		return fmt.Errorf("post-upgrade: %w", err)
	}
	logger.Info("plane upgrade completed", "plane", cfg.Plane, "rollback", rollback)
	if summary := u.Summary(); summary != nil {
		summary.Print()
	}
	return nil
}
