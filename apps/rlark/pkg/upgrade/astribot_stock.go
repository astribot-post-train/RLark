package upgrade

import (
	"fmt"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm"
	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm/types"
)

// loadDeployConfig reads what to install: the stored configuration read under the member Lease, or the mounted file.
func loadDeployConfig(config *Config) (*types.DeployConfig, error) {
	var deployConfig *types.DeployConfig
	var err error
	if config.StockDeployConfig != nil {
		deployConfig, err = types.ParseDeployConfig([]byte(*config.StockDeployConfig))
	} else {
		deployConfig, err = rlarkadm.LoadDeployConfig(config.DeployConfigPath)
	}
	if err != nil {
		return nil, fmt.Errorf("load deploy config: %w", err)
	}
	return deployConfig, validateUpgradeConfig(deployConfig, config.StockDataPlane, "stock upgrade")
}

// loadRollbackConfig reads what a failed upgrade returns to. The snapshot read under the member Lease is the only
// source when there is one, and an empty snapshot leaves nothing to return to (nil).
func loadRollbackConfig(config *Config, deployConfig *types.DeployConfig) (*types.DeployConfig, error) {
	if config.StockRollbackConfig == nil {
		rollbackConfig, err := rlarkadm.LoadDeployConfig(config.RollbackConfigPath)
		if err != nil {
			// Rollback config is optional for the upstream installer.
			logger := log.GetLogger()
			logger.Info("rollback config not found, using deploy config as fallback")
			return deployConfig, nil
		}
		return rollbackConfig, nil
	}
	if *config.StockRollbackConfig == "" {
		return nil, nil
	}
	rollbackConfig, err := types.ParseDeployConfig([]byte(*config.StockRollbackConfig))
	if err != nil {
		return nil, fmt.Errorf("parse locked stock rollback config: %w", err)
	}
	return rollbackConfig, validateUpgradeConfig(rollbackConfig, true, "locked stock rollback")
}

func validateUpgradeConfig(cfg *types.DeployConfig, requireStock bool, label string) error {
	if requireStock && (cfg.Plane != types.PlaneData || cfg.Kubernetes == nil) {
		return fmt.Errorf("%s requires a Kubernetes data-plane DeployConfig", label)
	}
	if err := cfg.ValidateForUpgrade(); err != nil {
		return fmt.Errorf("validate %s: %w", label, err)
	}
	return nil
}
