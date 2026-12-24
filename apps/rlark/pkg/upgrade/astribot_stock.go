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
	if config.StockDataPlane {
		return deployConfig, deployConfig.ValidateStockUpgrade("stock upgrade")
	}
	if err := deployConfig.ValidateForUpgrade(); err != nil {
		return nil, fmt.Errorf("validate stock upgrade: %w", err)
	}
	return deployConfig, nil
}

// loadRollbackConfig reads what a failed upgrade returns to. The snapshot read under the member Lease is the only
// source when there is one. An empty snapshot, or a mounted file that the stock installer cannot apply, leaves nothing to
// return to (nil).
func loadRollbackConfig(config *Config, deployConfig *types.DeployConfig) (*types.DeployConfig, error) {
	if config.StockRollbackConfig == nil {
		rollbackConfig, err := rlarkadm.LoadDeployConfig(config.RollbackConfigPath)
		if err != nil {
			// Rollback config is optional for the upstream installer.
			log.GetLogger().Info("rollback config not found, using deploy config as fallback")
			return deployConfig, nil
		}
		if config.StockDataPlane && !rollbackConfig.IsKubernetesDataPlane() {
			log.GetLogger().Info("rollback config is not a Kubernetes data-plane DeployConfig, a failed upgrade cannot be rolled back")
			return nil, nil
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
	return rollbackConfig, rollbackConfig.ValidateStockUpgrade("locked stock rollback")
}
