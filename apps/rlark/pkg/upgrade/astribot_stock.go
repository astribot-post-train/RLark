package upgrade

import (
	"context"
	"errors"
	"fmt"

	"github.com/go-logr/logr"

	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm"
	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm/types"
)

// LockedStock is a stock upgrade under the member's Lease: the configurations read under it, in place of the mounted
// files, and the check of the Lease before every write. An empty RollbackConfig leaves nothing to return to.
type LockedStock struct {
	DeployConfig   string
	RollbackConfig string
	CheckWrite     func(context.Context) error
}

// newLockedUpgrader takes both configurations from config.Locked.
func newLockedUpgrader(config *Config, logger logr.Logger) (*Upgrader, error) {
	upgrader := &Upgrader{config: config, logger: logger}
	var err error
	if upgrader.deployConfig, err = parseStockConfig(config.Locked.DeployConfig, "stock upgrade"); err != nil {
		return nil, err
	}
	if config.Locked.RollbackConfig != "" {
		if upgrader.rollbackConfig, err = parseStockConfig(config.Locked.RollbackConfig, "locked stock rollback"); err != nil {
			return nil, err
		}
	}
	if upgrader.healthChecker, err = NewHealthChecker("", DefaultHealthThreshold()); err != nil {
		logger.Info("failed to create health checker, health check will be skipped", "error", err)
	}
	return upgrader, nil
}

func parseStockConfig(data, label string) (*types.DeployConfig, error) {
	config, err := types.ParseDeployConfig([]byte(data))
	if err != nil {
		return nil, fmt.Errorf("parse %s config: %w", label, err)
	}
	return config, config.ValidateStockUpgrade(label)
}

// installStock applies a configuration to the upstream data-plane components.
func (u *Upgrader) installStock(ctx context.Context, config *types.DeployConfig, rollback bool) error {
	if config == nil {
		return errors.New("no verified rollback configuration")
	}
	return rlarkadm.UpgradeStockDataPlane(ctx, config, rollback, u.config.Locked.CheckWrite)
}
