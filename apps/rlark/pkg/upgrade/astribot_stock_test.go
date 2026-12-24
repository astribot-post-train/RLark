package upgrade

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm/types"
)

func TestStockRollbackFileMustBeAKubernetesDataPlane(t *testing.T) {
	target := &types.DeployConfig{Kind: "DeployConfig", Plane: types.PlaneData, Kubernetes: &types.KubernetesEnv{}}
	for _, tt := range []struct {
		name, file string
		stock      bool
		want       bool
	}{
		{"data plane", "plane: data\nkubernetes: {}\n", true, true},
		{"control plane", "plane: control\nkubernetes: {}\n", true, false},
		{"empty", "", true, false},
		{"upstream installer takes any plane", "plane: control\nkubernetes: {}\n", false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rollback.yaml")
			if err := os.WriteFile(path, []byte(tt.file), 0o600); err != nil {
				t.Fatal(err)
			}
			rollback, err := loadRollbackConfig(&Config{StockDataPlane: tt.stock, RollbackConfigPath: path}, target)
			if err != nil || (rollback != nil) != tt.want {
				t.Fatalf("rollback config = %+v, %v", rollback, err)
			}
		})
	}
}
