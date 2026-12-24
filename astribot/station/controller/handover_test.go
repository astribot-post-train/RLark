package controller

import (
	"context"
	"errors"
	"fmt"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	kubernetesfake "k8s.io/client-go/kubernetes/fake"
	clientscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestARobotIsTakenOverAndReturnedByItsAddonsScripts(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	_ = clientscheme.AddToScheme(scheme)
	_ = stationv1alpha1.AddToScheme(scheme)
	_ = rlarkv1alpha1.AddToScheme(scheme)
	addons := t.TempDir()
	if err := os.MkdirAll(filepath.Join(addons, "s1u-robot", "bootstrap", "handover"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"vendor.sh", "idle.sh", "settle.sh", "resume.sh", "release.sh", "release-entry.sh", "restore.sh"} {
		if err := os.WriteFile(filepath.Join(addons, "s1u-robot", "bootstrap", "handover", name), []byte("# "+name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	robot := newInstallRobot(t)
	robot.entry.behind[fmt.Sprintf("192.168.0.10:%d", robot.node.port())] = robot.node.address()
	// The x86's default route is its Orin, the entry device.
	robot.node.behind[fmt.Sprintf("192.168.0.11:%d", robot.entry.port())] = robot.entry.address()
	said := map[string]string{"ip -4 route show default": "default via 192.168.0.11 dev enp2s0 proto static metric 100\n"}
	robot.node.run = func(command string, stdin []byte) (string, uint32) {
		if command == "sudo -n true" {
			return "", 1
		}
		if command == "ip -4 route show default" {
			return said[command], 0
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
			Node:  stationv1alpha1.NodeClassHost{Address: "192.168.0.10", Port: robot.node.port(), User: "robot", Password: stationv1alpha1.SecretValue{Secret: "s1u-access", Key: "x86_password"}}}}}
	admission := &stationv1alpha1.NodeAdmission{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "s1u-314"}, Spec: stationv1alpha1.NodeAdmissionSpec{ClusterID: "cluster-a", Labels: map[string]string{stationv1alpha1.RobotHolderLabel: stationv1alpha1.RobotHeldVendor}}}
	managed := &rlarkv1alpha1.Node{}
	managed.SetNamespace(testNamespace)
	managed.SetName("s1u-314")
	op := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "return-1", UID: "return-uid"}, Spec: stationv1alpha1.NodeOperationSpec{Action: "Return", ClusterID: "cluster-a", NodeClass: "s1u", Admission: "s1u-314", NodeName: "s1u-314",
		SSH: &stationv1alpha1.NodeSSHConnection{HostKeyFingerprint: robot.node.fingerprint(), Jump: &stationv1alpha1.NodeSSHHop{Address: "127.0.0.1", HostKeyFingerprint: robot.entry.fingerprint()}}}}
	management := fake.NewClientBuilder().WithScheme(scheme).WithObjects(class, admission, managed, op, rlarkSecret("s1u-access", map[string]string{"password": "entry-secret", "x86_password": "node-secret"})).Build()
	member := kubernetesfake.NewSimpleClientset(&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "s1u-314", UID: "node-uid"}})
	driver := &InstallerJoinDriver{Reader: management, Writer: asStationController(t, management), Access: NodeClassAccess{Reader: management, Namespace: "default"}, Members: nodeMemberClients{"cluster-a": member}, AddonsDirs: []string{addons}, Now: time.Now}
	holder := func() string {
		t.Helper()
		stored := &stationv1alpha1.NodeAdmission{}
		if err := management.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: "s1u-314"}, stored); err != nil {
			t.Fatal(err)
		}
		return stored.Spec.Labels[stationv1alpha1.RobotHolderLabel]
	}
	run := func(stage OperationStage) (bool, error) {
		done, _, err := stage.run(&NodeLifecycleExecutor{Installer: driver}, ctx, op)
		return done, err
	}
	// The vendor's software has it: refused with what it says, and the robot stays the vendor's.
	said["# idle.sh"] = "busy=厂商遥操作在跑\n"
	if done, err := run(stageIdle); done || !errors.Is(err, ErrVendorBusy) || !strings.Contains(err.Error(), "厂商遥操作在跑") || holder() != stationv1alpha1.RobotHeldVendor {
		t.Fatalf("a busy robot: %v %v, held by %s", done, err, holder())
	}
	said["# idle.sh"] = "power=ready\nbusy=\n"
	power := func() string {
		t.Helper()
		if err := management.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: "s1u-314"}, managed); err != nil {
			t.Fatal(err)
		}
		return managed.GetLabels()[stationv1alpha1.RobotPowerLabel]
	}
	if power() != "" {
		t.Fatalf("the power wanted of a robot that was not taken: %s", power())
	}
	// Another writer of its NodeAdmission got there first: the operation looks again at a conflict instead of stopping.
	conflicted := &InstallerJoinDriver{Reader: management, Access: driver.Access, AddonsDirs: driver.AddonsDirs, Now: time.Now}
	conflicted.Writer = interceptor.NewClient(management, interceptor.Funcs{Update: func(_ context.Context, _ client.WithWatch, object client.Object, _ ...client.UpdateOption) error {
		return apierrors.NewConflict(schema.GroupResource{Resource: "nodeadmissions"}, object.GetName(), errors.New("modified"))
	}})
	if done, _, err := stageIdle.run(&NodeLifecycleExecutor{Installer: conflicted}, ctx, op); done || !apierrors.IsConflict(err) || holder() != stationv1alpha1.RobotHeldVendor {
		t.Fatalf("a conflicting idle: %v %v, held by %s", done, err, holder())
	}
	// Wanted as it is, so that nothing lowers or raises it.
	if done, err := run(stageIdle); !done || err != nil || holder() != stationv1alpha1.RobotHeldRLark || !strings.HasPrefix(power(), "ready.") {
		t.Fatalf("an idle robot: %v %v, held by %s, wanted %s", done, err, holder(), power())
	}
	said["# settle.sh"] = "wait=节点规格还没装上\n"
	if done, err := run(stageSettle); done || err != nil {
		t.Fatalf("a profile that is not there yet: %v %v", done, err)
	}
	said["# settle.sh"] = "wait=\n"
	if done, err := run(stageSettle); !done || err != nil {
		t.Fatalf("settled: %v %v", done, err)
	}
	// Somebody uses it: it stays RLark's, and nothing of its entry device is taken back.
	said["# release.sh"] = "busy=机器人在用\n"
	if done, err := run(stagePark); done || !errors.Is(err, ErrVendorBusy) || len(robot.entryScripts) != 0 {
		t.Fatalf("a robot in use: %v %v %q", done, err, robot.entryScripts)
	}
	said["# release.sh"] = "busy=\n"
	if done, err := run(stagePark); !done || err != nil || !strings.Contains(strings.Join(robot.entryScripts, ""), "# release-entry.sh") || holder() != stationv1alpha1.RobotHeldRLark ||
		!strings.Contains(robot.nodeScripts[len(robot.nodeScripts)-1], "# vendor.sh\n# restore.sh\n") {
		t.Fatalf("park: %v %v %q", done, err, robot.entryScripts)
	}
	// Its Orin took another address on the site's network: the x86 is reached through its tunnel, the Orin through it.
	robot.entryScripts = nil
	tunneled := op.DeepCopy()
	tunneled.Spec.SSH.Jump.Address = "127.0.0.2"
	stored := &stationv1alpha1.NodeAdmission{}
	if err := management.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: "s1u-314"}, stored); err != nil {
		t.Fatal(err)
	}
	stored.Status.Address = "127.0.0.1"
	if err := management.Update(ctx, stored); err != nil {
		t.Fatal(err)
	}
	if done, _, err := stagePark.run(&NodeLifecycleExecutor{Installer: driver}, ctx, tunneled); !done || err != nil || !strings.Contains(strings.Join(robot.entryScripts, ""), "# release-entry.sh") {
		t.Fatalf("park through the tunnel: %v %v %q", done, err, robot.entryScripts)
	}
	if done, _, err := stageSettle.run(&NodeLifecycleExecutor{Installer: driver}, ctx, tunneled); !done || err != nil {
		t.Fatalf("settle through the tunnel: %v %v", done, err)
	}
	// One that takes the connection and never answers is not waited out: the tunnel is tried beside it.
	silent, err := net.Listen("tcp", net.JoinHostPort("127.0.0.3", strconv.Itoa(int(robot.entry.port()))))
	if err != nil {
		t.Fatal(err)
	}
	defer silent.Close()
	go func() {
		for {
			if _, err := silent.Accept(); err != nil {
				return
			}
		}
	}()
	tunneled.Spec.SSH.Jump.Address = "127.0.0.3"
	began := time.Now()
	if done, _, err := stageSettle.run(&NodeLifecycleExecutor{Installer: driver}, ctx, tunneled); !done || err != nil || time.Since(began) > 5*time.Second {
		t.Fatalf("settle beside a silent entry device: %v %v after %s", done, err, time.Since(began))
	}
	// Nor does a site's hub that refuses at once, its relay starting anew, keep RLark from the tunnel.
	tunneled.Spec.SSH.Jump.Via = "127.0.0.4:1"
	if done, _, err := stageSettle.run(&NodeLifecycleExecutor{Installer: driver}, ctx, tunneled); !done || err != nil {
		t.Fatalf("settle beside a hub that does not answer: %v %v", done, err)
	}
	kept := func() string {
		t.Helper()
		stored := &stationv1alpha1.NodeAdmission{}
		if err := management.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: "s1u-314"}, stored); err != nil {
			t.Fatal(err)
		}
		return stored.Annotations[RobotKeptAnnotation]
	}
	// Hold reads neither the class nor its passwords.
	hold := op.DeepCopy()
	hold.Spec.NodeClass = "absent"
	executor := &NodeLifecycleExecutor{Management: driver.Writer, Reader: driver.Reader, Now: driver.Now, Installer: driver}
	if done, _, err := executor.Execute(ctx, hold, stageHold); !done || err != nil || holder() != stationv1alpha1.RobotHeldVendor || kept() == "" {
		t.Fatalf("hold: %v %v, held by %s, kept %q", done, err, holder(), kept())
	}
	said["# resume.sh"] = "install-spec=v1-abc.f00d\ngone=\n"
	if done, _, err := stageResume.run(&NodeLifecycleExecutor{Installer: conflicted}, ctx, op); done || !apierrors.IsConflict(err) || holder() != stationv1alpha1.RobotHeldVendor {
		t.Fatalf("a conflicting resume: %v %v, held by %s", done, err, holder())
	}
	if done, err := run(stageResume); !done || err != nil || holder() != stationv1alpha1.RobotHeldRLark || !strings.Contains(robot.nodeScripts[len(robot.nodeScripts)-1], "POWER='"+power()+"'\n# resume.sh") {
		t.Fatalf("resume: %v %v, held by %s", done, err, holder())
	}
	recorded := &stationv1alpha1.NodeOperation{}
	if err := management.Get(ctx, types.NamespacedName{Namespace: testNamespace, Name: "return-1"}, recorded); err != nil || recorded.Annotations[installSpecOperation] != "v1-abc.f00d" {
		t.Fatalf("what the robot was installed from: %q %v", recorded.Annotations[installSpecOperation], err)
	}
	// The Node it registers is a new one: the installer's annotations are written on it again, without a login.
	scripts := len(robot.nodeScripts)
	op.Status.NodeUID = "node-uid"
	if done, err := run(stageDeclare); !done || err != nil || len(robot.nodeScripts) != scripts {
		t.Fatalf("declare: %v %v %q", done, err, robot.nodeScripts[scripts:])
	}
	node, err := member.CoreV1().Nodes().Get(ctx, "s1u-314", metav1.GetOptions{})
	if err != nil || node.Annotations["rlark.io/node-install-spec"] != "v1-abc.f00d" || node.Annotations["rlark.io/node-install-state"] != "ok" {
		t.Fatalf("declared: %v %v", node.Annotations, err)
	}
	// Its components are gone: it is its vendor's again, and is joined in full when it is asked for again.
	said["# resume.sh"] = "gone=/etc/kubernetes/kubelet.conf\n"
	if done, err := run(stageResume); done || !errors.Is(err, ErrInstallerFailed) || holder() != stationv1alpha1.RobotHeldVendor || kept() != "" {
		t.Fatalf("a robot without its components: %v %v, held by %s, kept %q", done, err, holder(), kept())
	}
	// A machine joined for RLark straight away has no management Node yet: its vendor's software lets go all the same.
	if err := management.Delete(ctx, managed); err != nil {
		t.Fatal(err)
	}
	if done, err := run(stageIdle); !done || err != nil || holder() != stationv1alpha1.RobotHeldRLark || !strings.Contains(robot.nodeScripts[len(robot.nodeScripts)-1], "# vendor.sh\n# idle.sh\n") {
		t.Fatalf("idle before the robot is a Node: %v %v, held by %s", done, err, holder())
	}
}
