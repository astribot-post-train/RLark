package controller

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

func TestAHeldRobotIsANodeThatIsOnlineWhileItsTunnelAnswers(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	_ = stationv1alpha1.AddToScheme(scheme)
	_ = coordinationv1.AddToScheme(scheme)
	_ = rlarkv1alpha1.AddToScheme(scheme)
	admission := &stationv1alpha1.NodeAdmission{ObjectMeta: metav1.ObjectMeta{Namespace: "robots", Name: "s1u-314"},
		Spec: stationv1alpha1.NodeAdmissionSpec{ClusterID: "robots", Labels: map[string]string{"rlark.io/robot-model": "s1u", rlarkv1alpha1.LabelNodeCategory: "robot", stationv1alpha1.RobotHolderLabel: stationv1alpha1.RobotHeldVendor}, PublicKey: "a2V5",
			Machine: &stationv1alpha1.NodeMachine{Category: stationv1alpha1.MachineCategoryRobot, Model: "s1u"}},
		Status: stationv1alpha1.NodeAdmissionStatus{Phase: stationv1alpha1.NodeAdmissionRedeemed, Config: `{"interface":"st-wg0"}`, Address: "10.254.240.12"}}
	pending := &stationv1alpha1.NodeAdmission{ObjectMeta: metav1.ObjectMeta{Namespace: "robots", Name: "s1u-114"},
		Spec: stationv1alpha1.NodeAdmissionSpec{ClusterID: "robots", Labels: map[string]string{stationv1alpha1.RobotHolderLabel: stationv1alpha1.RobotHeldVendor}}}
	status := &rlarkv1alpha1.Node{}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(status, &stationv1alpha1.NetworkEnrollment{}).WithObjects(admission, pending).Build()
	answers, now := true, time.Now().Truncate(time.Second)
	r := &HeldRobotReconciler{Client: asStationController(t, c), Reader: c, Answers: func(_ context.Context, address string) bool { return answers && address == "10.254.240.12" }, Now: func() time.Time { return now }, Digest: "d"}
	run := func(name string) reconcile.Result {
		t.Helper()
		result, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: "robots", Name: name}})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	run("s1u-314")
	node := &rlarkv1alpha1.Node{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "robots", Name: "s1u-314"}, node); err != nil {
		t.Fatal(err)
	}
	if !node.Spec.Unschedulable || node.Labels["rlark.io/robot-model"] != "s1u" || node.Annotations[rlarkv1alpha1.LabelNodeCategory] != "robot" || len(node.Status.Addresses) != 1 {
		t.Fatalf("the Node of a held robot: %+v", node)
	}
	lease := &coordinationv1.Lease{}
	renewed := func() time.Time {
		t.Helper()
		if err := c.Get(ctx, client.ObjectKey{Namespace: "robots", Name: "node-heartbeat-s1u-314"}, lease); err != nil {
			t.Fatal(err)
		}
		return lease.Spec.RenewTime.Time
	}
	if !renewed().Equal(now) {
		t.Fatalf("the heartbeat of a robot that answers: %v, not %v", renewed(), now)
	}
	// Its record is there as if its own agent reported, of the Node it has.
	record := &stationv1alpha1.NetworkEnrollment{}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "robots", Name: "s1u-314"}, record); err != nil {
		t.Fatal(err)
	}
	seen := record.Status.Observation
	if record.Spec.PublicKey != "a2V5" || record.Spec.NodeUID != string(node.GetUID()) || seen == nil || seen.NodeUID != record.Spec.NodeUID || !seen.ReportedAt.Time.Equal(now) ||
		seen.Wireguard == nil || seen.Wireguard.Addresses[0] != "10.254.240.12/32" || seen.Identity.Model != "s1u" || record.Labels[stationv1alpha1.RobotHolderLabel] != stationv1alpha1.RobotHeldVendor {
		t.Fatalf("the record of a held robot: %+v %+v", record.Spec, seen)
	}
	// One that no longer answers goes offline when its lease runs out.
	first := now
	answers, now = false, now.Add(time.Minute)
	if result := run("s1u-314"); result.RequeueAfter == 0 || !renewed().Equal(first) {
		t.Fatalf("a robot that does not answer: %+v, renewed %v", result, renewed())
	}
	// It runs no agent, so a probe it does not answer is not a fault of the network.
	record.Status.TunnelAddress, record.Status.Node = "10.254.240.12", &stationv1alpha1.NetworkEnrollmentNode{State: stationv1alpha1.NodeStateBound}
	if err := c.Status().Update(ctx, record); err != nil {
		t.Fatal(err)
	}
	if live, err := (&NodeReconciler{Client: c}).livePeers(ctx, []string{"10.254.240.12"}); err != nil || len(live) != 0 {
		t.Fatalf("peers that should have answered: %v %v", live, err)
	}
	// A machine without its tunnel is no node yet.
	run("s1u-114")
	if err := c.Get(ctx, client.ObjectKey{Namespace: "robots", Name: "s1u-114"}, node); !apierrors.IsNotFound(err) {
		t.Fatalf("a machine that has no tunnel: %v", err)
	}
}

func TestAMachineThatRunsNoContainersIsSentTheInstallerWithoutImages(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	whole := filepath.Join(t.TempDir(), "installer.tar")
	file, err := os.Create(whole)
	if err != nil {
		t.Fatal(err)
	}
	out := tar.NewWriter(file)
	for _, name := range []string{"./install.sh", "./images/calico.tar", "./bin/station-gateway"} {
		if err := out.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: 4, Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = out.Write([]byte("data"))
	}
	_, _ = out.Close(), file.Close()
	d := &InstallerJoinDriver{BundleFile: whole}
	small, digest, err := d.bundle(true)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(small)
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != digest {
		t.Fatalf("the digest is not the file's")
	}
	var names []string
	for in := tar.NewReader(bytes.NewReader(data)); ; {
		header, err := in.Next()
		if err != nil {
			break
		}
		names = append(names, header.Name)
	}
	if strings.Join(names, " ") != "./install.sh ./bin/station-gateway" {
		t.Fatalf("sent: %v", names)
	}
	if same, _, err := d.bundle(false); err != nil || same != whole {
		t.Fatalf("the whole installer: %s %v", same, err)
	}
}

// A robot returned while it did not answer has its handover owed: once its tunnel answers, its Machine is no longer
// offline, which has the Machine's reconciler return it with the robot (machine_reconciler_test).
func TestAHeldRobotThatAnswersAgainHasItsOwedHandoverDone(t *testing.T) {
	ctx := context.Background()
	scheme := runtime.NewScheme()
	_ = stationv1alpha1.AddToScheme(scheme)
	_ = coordinationv1.AddToScheme(scheme)
	_ = rlarkv1alpha1.AddToScheme(scheme)
	admission := &stationv1alpha1.NodeAdmission{ObjectMeta: metav1.ObjectMeta{Namespace: "robots", Name: "s1u-093", Annotations: map[string]string{HandoverOwedAnnotation: "2026-12-08T07:00:00Z"}},
		Spec:   stationv1alpha1.NodeAdmissionSpec{ClusterID: "robots", Labels: map[string]string{stationv1alpha1.RobotHolderLabel: stationv1alpha1.RobotHeldVendor}, PublicKey: "a2V5"},
		Status: stationv1alpha1.NodeAdmissionStatus{Phase: stationv1alpha1.NodeAdmissionJoined, Address: "10.254.240.48"}}
	machine := &stationv1alpha1.Machine{ObjectMeta: metav1.ObjectMeta{Namespace: "machines", Name: "lab-093"},
		Spec:   stationv1alpha1.MachineSpec{Admit: &stationv1alpha1.MachineAdmit{ClusterID: "robots", Holder: stationv1alpha1.RobotHeldVendor, Offline: true, RequestedBy: "alice"}},
		Status: stationv1alpha1.MachineStatus{NodeName: "s1u-093", ClusterID: "robots"}}
	status := &rlarkv1alpha1.Node{}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(status, &stationv1alpha1.NetworkEnrollment{}, machine).WithObjects(admission, machine).Build()
	answers := false
	r := &HeldRobotReconciler{Client: asStationController(t, c), Reader: c, Machines: "machines", Answers: func(context.Context, string) bool { return answers }, Now: time.Now, Digest: "d"}
	offline := func() bool {
		t.Helper()
		if _, err := r.Reconcile(ctx, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(admission)}); err != nil {
			t.Fatal(err)
		}
		stored := &stationv1alpha1.Machine{}
		if err := c.Get(ctx, client.ObjectKeyFromObject(machine), stored); err != nil {
			t.Fatal(err)
		}
		return stored.Spec.Admit.Offline
	}
	if !offline() {
		t.Fatal("a robot that does not answer had its handover started")
	}
	answers = true
	if offline() {
		t.Fatal("a robot that answers again still waits for its handover")
	}
}
