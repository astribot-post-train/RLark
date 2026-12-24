package upgrade

import (
	"strings"
	"testing"
)

func TestLockedUpgraderRollsBackOnlyToAStockSnapshot(t *testing.T) {
	const stock = "apiVersion: rlark.io/v1alpha1\nkind: DeployConfig\nplane: data\ncontrol-plane-address: https://fixture.invalid:8443\nkubernetes:\n  agent-image: rlark-stock\n  image: rlark-stock\n"
	for _, tt := range []struct{ name, deploy, rollback, wantErr string }{
		{"snapshot", stock, stock, ""},
		{"control-plane target", "plane: control\nkubernetes: {}\n", stock, "stock upgrade requires a Kubernetes data-plane"},
		{"control-plane snapshot", stock, "plane: control\nkubernetes: {}\n", "locked stock rollback requires a Kubernetes data-plane"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			upgrader, err := NewUpgrader(&Config{Locked: &LockedStock{DeployConfig: tt.deploy, RollbackConfig: tt.rollback}})
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("got %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil || upgrader.rollbackConfig == nil {
				t.Fatalf("the snapshot was not taken: %+v, %v", upgrader, err)
			}
		})
	}

	upgrader, err := NewUpgrader(&Config{Locked: &LockedStock{DeployConfig: stock}})
	if err != nil {
		t.Fatal(err)
	}
	if err := upgrader.Rollback(t.Context()); err == nil || !strings.Contains(err.Error(), "no verified rollback configuration") {
		t.Fatalf("an upgrade without a snapshot could be rolled back: %v", err)
	}
}
