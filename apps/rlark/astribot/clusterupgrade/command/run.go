// Package command dispatches Astribot's dedicated upgrade executor modes.
package command

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/upgrade"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
)

const (
	ExitSuccess             = 0
	ExitUpgradeFailed       = 1
	ExitRolledBack          = 2
	ExitRollbackFailed      = 3
	ExitPrecheckFailed      = 4
	ExitExecutorInterrupted = 143
)

// Run handles an Astribot execution mode and returns whether it selected one.
func Run(ctx context.Context, mode string) (bool, int) {
	logger := log.GetLogger()
	if brokerConfig := os.Getenv("RLARK_NODE_IMAGE_BROKER_CONFIG"); brokerConfig != "" {
		if err := clusterupgrade.ServeNodeImageBroker(ctx, brokerConfig); err != nil {
			logger.Error(err, "node image broker stopped")
			return true, ExitPrecheckFailed
		}
		return true, ExitSuccess
	}
	switch mode {
	case "":
		return false, 0
	case clusterupgrade.DriverStock:
		if os.Getenv("RLARK_UPGRADE_STOCK_LOCK") != "1" {
			return false, 0
		}
	case clusterupgrade.ClusterOnlyMode, clusterupgrade.ManagedNodeMode:
	default:
		logger.Error(fmt.Errorf("unrecognized upgrade execution mode"), "invalid configuration")
		return true, ExitPrecheckFailed
	}
	config := &upgrade.Config{
		StockDataPlane:      true,
		DeployConfigPath:    utils.GetEnv("DEPLOY_CONFIG", "/etc/rlark/deploy-config.yaml"),
		AutoRollback:        utils.GetEnvBool("AUTO_ROLLBACK", true),
		HealthCheckTimeout:  utils.GetEnvDuration("HEALTH_CHECK_TIMEOUT", 5*time.Minute),
		HealthCheckInterval: utils.GetEnvDuration("HEALTH_CHECK_INTERVAL", 10*time.Second),
	}
	identity := clusterupgrade.ExecutorIdentity{ChildUID: os.Getenv("RLARK_UPGRADE_JOB_UID"), PodName: os.Getenv("POD_NAME"), PodUID: os.Getenv("POD_UID")}
	if mode == clusterupgrade.DriverStock {
		return true, runLockedStock(ctx, config, identity)
	}
	data, err := os.ReadFile(config.DeployConfigPath)
	if err != nil {
		logger.Error(err, "read image-only upgrade config")
		return true, ExitPrecheckFailed
	}
	err = clusterupgrade.RunInCluster(ctx, clusterupgrade.JobRequest{
		JobUID: identity.ChildUID, PodName: identity.PodName, PodUID: identity.PodUID,
		Mode: mode, Cluster: os.Getenv("RLARK_UPGRADE_CLUSTER"), ChildName: os.Getenv("RLARK_UPGRADE_CHILD_NAME"),
		Deployment: os.Getenv("RLARK_UPGRADE_DEPLOYMENT"), DeployConfig: string(data),
		AutoRollback: config.AutoRollback, HealthTimeout: config.HealthCheckTimeout,
	})
	if err != nil {
		logger.Error(err, "image-only upgrade completed with an error")
		clusterupgrade.WriteJobDiagnostic(err)
		if isInterrupted(ctx, err) {
			return true, ExitExecutorInterrupted
		}
	}
	return true, exitCode(err)
}

func runLockedStock(ctx context.Context, config *upgrade.Config, identity clusterupgrade.ExecutorIdentity) int {
	logger := log.GetLogger()
	fromState := os.Getenv("RLARK_UPGRADE_STOCK_CONFIG_FROM_STATE") == "1"
	var requested []byte
	if !fromState {
		var err error
		requested, err = os.ReadFile(config.DeployConfigPath)
		if err != nil {
			logger.Error(err, "read locked stock deploy config")
			return ExitPrecheckFailed
		}
	}
	stock, err := clusterupgrade.HoldStockInCluster(ctx, identity)
	if err != nil {
		logger.Error(err, "acquire stock upgrade lease")
		clusterupgrade.WriteJobDiagnostic(err)
		if ctx.Err() != nil || errors.Is(err, clusterupgrade.ErrExecutorInterrupted) {
			return ExitExecutorInterrupted
		}
		return ExitPrecheckFailed
	}
	err = stock.Run(string(requested), fromState, config.AutoRollback, func(effective, baseline string) (clusterupgrade.StockOperations, error) {
		config.StockDeployConfig = &effective
		config.StockRollbackConfig = &baseline
		config.CheckStockWrite = stock.Check
		return upgrade.NewUpgrader(config)
	})
	// Keep the Lease of an interrupted attempt so its replacement Pod resumes it.
	if isInterrupted(ctx, err) {
		stock.RetainForRecovery()
		return ExitExecutorInterrupted
	}
	stock.Release()
	if err == nil {
		logger.Info("stock upgrade completed successfully")
	} else {
		logger.Error(err, "stock upgrade completed with an error")
		clusterupgrade.WriteJobDiagnostic(err)
	}
	return exitCode(err)
}

func isInterrupted(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, clusterupgrade.ErrExecutorInterrupted) || errors.Is(err, clusterupgrade.ErrLeaseLost)
}

// exitCode maps a finished executor result onto the Job's Pod failure policy.
func exitCode(err error) int {
	switch {
	case err == nil:
		return ExitSuccess
	case errors.Is(err, clusterupgrade.ErrRolledBack):
		return ExitRolledBack
	case errors.Is(err, clusterupgrade.ErrRollbackFailed):
		return ExitRollbackFailed
	default:
		return ExitUpgradeFailed
	}
}
