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
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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
	for _, name := range []string{"idle.sh", "settle.sh", "resume.sh", "release.sh", "release-entry.sh", "restore.sh"} {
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
	managed := &unstructured.Unstructured{}
	managed.SetGroupVersionKind(rlarkNodeGVK)
	managed.SetNamespace(testNamespace)
	managed.SetName("s1u-314")
	management := fake.NewClientBuilder().WithScheme(scheme).WithObjects(class, admission, managed, rlarkSecret("s1u-access", map[string]string{"password": "entry-secret", "x86_password": "node-secret"})).Build()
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
	said["# idle.sh"] = "power=ready\nbusy=\n"
	power := func() string {
		t.Helper()
		if err := management.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: "s1u-314"}, managed); err != nil {
			t.Fatal(err)
		}
		return managed.GetLabels()[robotPowerLabel]
	}
	if power() != "" {
		t.Fatalf("the power wanted of a robot that was not taken: %s", power())
	}
	// Wanted as it is, so that nothing lowers or raises it.
	if done, err := run("Idle"); !done || err != nil || holder() != RobotHeldRLark || !strings.HasPrefix(power(), "ready.") {
		t.Fatalf("an idle robot: %v %v, held by %s, wanted %s", done, err, holder(), power())
	}
	said["# settle.sh"] = "wait=节点规格还没装上\n"
	if done, err := run("Settle"); done || err != nil {
		t.Fatalf("a profile that is not there yet: %v %v", done, err)
	}
	said["# settle.sh"] = "wait=\n"
	if done, err := run("Settle"); !done || err != nil {
		t.Fatalf("settled: %v %v", done, err)
	}
	// Somebody uses it: it stays RLark's, and nothing of its entry device is taken back.
	said["# release.sh"] = "busy=机器人在用\n"
	if done, err := run("Park"); done || !errors.Is(err, ErrVendorBusy) || len(robot.entryScripts) != 0 {
		t.Fatalf("a robot in use: %v %v %q", done, err, robot.entryScripts)
	}
	said["# release.sh"] = "busy=\n"
	if done, err := run("Park"); !done || err != nil || !strings.Contains(strings.Join(robot.entryScripts, ""), "# release-entry.sh") || holder() != RobotHeldRLark ||
		!strings.Contains(robot.nodeScripts[len(robot.nodeScripts)-1], "# restore.sh") {
		t.Fatalf("park: %v %v %q", done, err, robot.entryScripts)
	}
	kept := func() string {
		t.Helper()
		stored := &stationv1alpha1.NodeAdmission{}
		if err := management.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: "s1u-314"}, stored); err != nil {
			t.Fatal(err)
		}
		return stored.Annotations[RobotKeptAnnotation]
	}
	if done, err := run("Hold"); !done || err != nil || holder() != RobotHeldVendor || kept() == "" {
		t.Fatalf("hold: %v %v, held by %s, kept %q", done, err, holder(), kept())
	}
	said["# resume.sh"] = "gone=\n"
	if done, err := run("Resume"); !done || err != nil || holder() != RobotHeldRLark || !strings.Contains(robot.nodeScripts[len(robot.nodeScripts)-1], "POWER="+power()+"\n# resume.sh") {
		t.Fatalf("resume: %v %v, held by %s", done, err, holder())
	}
	// The Node it registers is a new one: the installer's annotations are written on it again.
	if done, err := run("Declare"); !done || err != nil || !strings.Contains(robot.nodeScripts[len(robot.nodeScripts)-1], `annotate node s1u-314 --overwrite "rlark.io/node-install-spec=$(cat $B/tag).$(cat /etc/rlark/node-install)" rlark.io/node-install-state=ok`) {
		t.Fatalf("declare: %v %v %q", done, err, robot.nodeScripts[len(robot.nodeScripts)-1])
	}
	// Its components are gone: it is its vendor's again, and is joined in full when it is asked for again.
	said["# resume.sh"] = "gone=/etc/kubernetes/kubelet.conf\n"
	if done, err := run("Resume"); done || !errors.Is(err, ErrInstallerFailed) || holder() != RobotHeldVendor || kept() != "" {
		t.Fatalf("a robot without its components: %v %v, held by %s, kept %q", done, err, holder(), kept())
	}
}
