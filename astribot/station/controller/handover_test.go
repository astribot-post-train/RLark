package controller

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestARobotIsTakenOverAndReturnedByItsAddonsScripts(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	_ = clientscheme.AddToScheme(scheme)
	_ = stationv1alpha1.AddToScheme(scheme)
	addons := t.TempDir()
	if err := os.MkdirAll(filepath.Join(addons, "s1u-robot", "bootstrap", "handover"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"idle.sh", "release.sh", "release-entry.sh", "restart.sh"} {
		if err := os.WriteFile(filepath.Join(addons, "s1u-robot", "bootstrap", "handover", name), []byte("# "+name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	robot := newInstallRobot(t)
	said := map[string]string{}
	robot.node.run = func(command string, stdin []byte) (string, uint32) {
		if command == "sudo -n true" {
			return "", 1
		}
		text := strings.TrimPrefix(string(stdin), "node-secret\n")
		robot.nodeScripts = append(robot.nodeScripts, text)
		for name, answer := range said {
			if strings.Contains(text, name) {
				return answer, 0
			}
		}
		return "busy=\n", 0
	}
	class := &stationv1alpha1.NodeClass{ObjectMeta: metav1.ObjectMeta{Name: "s1u"}, Spec: stationv1alpha1.NodeClassSpec{
		Uplink: &stationv1alpha1.NodeClassUplink{Setup: stationv1alpha1.NodeClassUplinkSetup{Addon: "s1u-robot", Path: "bootstrap/orin-uplink.sh"}},
		Access: &stationv1alpha1.NodeClassAccess{
			Entry: stationv1alpha1.NodeClassEntry{Port: robot.entry.port(), User: "orin", Password: stationv1alpha1.SecretValue{Secret: "s1u-access", Key: "password"}},
			Node:  stationv1alpha1.NodeClassHost{Address: "192.168.0.10", Port: 22, User: "robot", Password: stationv1alpha1.SecretValue{Secret: "s1u-access", Key: "x86_password"}}}}}
	admission := &stationv1alpha1.NodeAdmission{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "s1u-314"}, Spec: stationv1alpha1.NodeAdmissionSpec{ClusterID: "cluster-a", Labels: map[string]string{RobotHolderLabel: RobotHeldVendor}}}
	management := fake.NewClientBuilder().WithScheme(scheme).WithObjects(class, admission, rlarkSecret("s1u-access", map[string]string{"password": "entry-secret", "x86_password": "node-secret"})).Build()
	driver := &InstallerJoinDriver{Reader: management, Writer: management, Access: NodeClassAccess{Reader: management, Namespace: "default"}, AddonsDirs: []string{addons}}
	op := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "return-1", UID: "return-uid"}, Spec: stationv1alpha1.NodeOperationSpec{Action: "Return", NodeClass: "s1u", Admission: "s1u-314", NodeName: "s1u-314",
		SSH: &stationv1alpha1.NodeSSHConnection{HostKeyFingerprint: robot.node.fingerprint(), Jump: &stationv1alpha1.NodeSSHHop{Address: "127.0.0.1", HostKeyFingerprint: robot.entry.fingerprint()}}}}
	holder := func() string {
		t.Helper()
		stored := &stationv1alpha1.NodeAdmission{}
		if err := management.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: "s1u-314"}, stored); err != nil {
			t.Fatal(err)
		}
		return stored.Spec.Labels[RobotHolderLabel]
	}
	run := func(stage string) (bool, error) {
		done, _, err := driver.Execute(ctx, op, stage)
		return done, err
	}
	// The vendor's software has it: refused with what it says, and the robot stays the vendor's.
	said["# idle.sh"] = "busy=厂商遥操作在跑\n"
	if done, err := run("Idle"); done || !errors.Is(err, ErrVendorBusy) || !strings.Contains(err.Error(), "厂商遥操作在跑") || holder() != RobotHeldVendor {
		t.Fatalf("a busy robot: %v %v, held by %s", done, err, holder())
	}
	said["# idle.sh"] = "busy=\n"
	if done, err := run("Idle"); !done || err != nil || holder() != RobotHeldRLark {
		t.Fatalf("an idle robot: %v %v, held by %s", done, err, holder())
	}
	if done, err := run("Reach"); !done || err != nil {
		t.Fatalf("reach: %v %v", done, err)
	}
	if done, err := run("Release"); !done || err != nil || !strings.Contains(strings.Join(robot.entryScripts, ""), "# release-entry.sh") || !strings.Contains(strings.Join(robot.nodeScripts, ""), "# release.sh") || holder() != RobotHeldRLark {
		t.Fatalf("release: %v %v %q", done, err, robot.entryScripts)
	}
	// It restarts once, and is done when it has come back under another boot.
	boot := "restart-return-uid\nboot="
	said[boot] = "new\n"
	if done, err := run("Restart"); done || err != nil || holder() != RobotHeldVendor || !strings.Contains(robot.nodeScripts[len(robot.nodeScripts)-1], "# restart.sh") {
		t.Fatalf("the restart asked: %v %v", done, err)
	}
	asked := len(robot.nodeScripts)
	said[boot] = "\n"
	if done, err := run("Restart"); done || err != nil || len(robot.nodeScripts) != asked+1 {
		t.Fatalf("a restart under way is not asked again: %v %v", done, err)
	}
	said[boot] = "late\n"
	if _, err := run("Restart"); err == nil || !strings.Contains(err.Error(), "has not restarted") {
		t.Fatalf("a restart that did not happen: %v", err)
	}
	said[boot] = "restarted\n"
	if done, err := run("Restart"); !done || err != nil {
		t.Fatalf("back: %v %v", done, err)
	}
	// A model whose Addon publishes nothing is not taken out of its cluster.
	if err := os.Remove(filepath.Join(addons, "s1u-robot", "bootstrap", "handover", "restart.sh")); err != nil {
		t.Fatal(err)
	}
	if done, err := run("Reach"); done || err == nil {
		t.Fatalf("reach without its scripts: %v %v", done, err)
	}
}
