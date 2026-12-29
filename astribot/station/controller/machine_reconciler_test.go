package controller

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/sshlogin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// machineInspections answers an inspection by the entry address it is made at.
type machineInspections struct {
	mu      sync.Mutex
	seen    map[string]MachineInspection
	refused map[string]error
	calls   int
}

func (m *machineInspections) Inspect(_ context.Context, _ string, at MachineAddress) (MachineInspection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls++
	return m.seen[at.Entry], m.refused[at.Entry]
}

type machineClusters map[string]string

func (m machineClusters) Namespace(_ context.Context, clusterID string) (string, error) {
	return m[clusterID], nil
}

const factoryKey = "SHA256:fffffffffffffffffffffffffffffffffffffffffff"

func machineFixture(t *testing.T, objects ...client.Object) (*MachineReconciler, client.Client, *machineInspections) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := stationv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	_ = rlarkv1alpha1.AddToScheme(scheme)
	_ = clientscheme.AddToScheme(scheme)
	class := &stationv1alpha1.NodeClass{ObjectMeta: metav1.ObjectMeta{Name: "s1u"}, Spec: stationv1alpha1.NodeClassSpec{Kind: stationv1alpha1.MachineCategoryRobot, Model: "s1u",
		Labels: map[string]string{"rlark.io/robot-model": "s1u", "rlark.io/robot-body": "s1u"}, Taints: []string{"rlark.io/node-category=robot:NoSchedule"},
		Naming:    &stationv1alpha1.NodeClassNaming{NodeName: "s1u-%02d-x86", Labels: map[string]string{"rlark.io/robot-id": "s1u-%02d"}},
		Discovery: &stationv1alpha1.NodeClassDiscovery{HostKeyFingerprints: []string{factoryKey}},
		Access: &stationv1alpha1.NodeClassAccess{
			Entry: stationv1alpha1.NodeClassEntry{Port: 22, User: "orin", SerialFile: "/proc/device-tree/serial-number", RotateHostKey: true, Password: stationv1alpha1.SecretValue{Secret: "s1u-access", Key: "password"}},
			Node:  stationv1alpha1.NodeClassHost{Address: "192.168.0.10", Port: 22, User: "robot", Password: stationv1alpha1.SecretValue{Secret: "s1u-access", Key: "x86_password"}}}}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&stationv1alpha1.Machine{}, &stationv1alpha1.NodeOperation{}).WithObjects(append(objects, class, &stationv1alpha1.RobotModel{ObjectMeta: metav1.ObjectMeta{Name: "s1u"}})...).Build()
	inspections := &machineInspections{seen: map[string]MachineInspection{}, refused: map[string]error{}}
	return &MachineReconciler{Client: asStationController(t, c), Reader: c, Inspector: inspections, Clusters: machineClusters{"robots": "agents-robots"}, Namespace: "station-system", Now: time.Now}, c, inspections
}

func TestUnclassifiedCandidateDoesNotAttemptRobotInspection(t *testing.T) {
	ctx := context.Background()
	machine := discoveredMachine(1, false)
	machine.Spec.NodeClass = ""
	r, c, inspections := machineFixture(t, machine)
	if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
		t.Fatal(err)
	}
	stored := &stationv1alpha1.Machine{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(machine), stored); err != nil {
		t.Fatal(err)
	}
	if inspections.calls != 0 || stored.Status.Problem != "" || stored.Status.Phase != stationv1alpha1.MachineDiscovered {
		t.Fatalf("unclassified candidate inspection count=%d status=%+v", inspections.calls, stored.Status)
	}
}

func TestServerMachineProjectsNodeJoinWithoutRobotInspection(t *testing.T) {
	ctx := context.Background()
	machine := discoveredMachine(2, false)
	machine.Spec.NodeClass = ""
	machine.Spec.Admit = &stationv1alpha1.MachineAdmit{ClusterID: "robots", Type: stationv1alpha1.MachineCategoryServer, RequestedBy: "alice", RequestedAt: metav1.Now()}
	// Looked at between its admission and its NodeJoin's creation.
	machine.Status.Problem, machine.Status.Message = stationv1alpha1.MachineJoinNotStarted, "Server admission exists but its NodeJoin has not been created"
	join := &rlarkv1alpha1.NodeJoin{ObjectMeta: metav1.ObjectMeta{Name: "robots.server-02", Labels: map[string]string{stationv1alpha1.MachineLabel: machine.Name}},
		Spec:   rlarkv1alpha1.NodeJoinSpec{ClusterID: "robots", NodeName: "server-02"},
		Status: rlarkv1alpha1.NodeJoinStatus{StagedRunStatus: rlarkv1alpha1.StagedRunStatus{Phase: "Running", Stage: "Install"}}}
	r, c, inspections := machineFixture(t, machine, join)
	if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
		t.Fatal(err)
	}
	stored := &stationv1alpha1.Machine{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(machine), stored); err != nil {
		t.Fatal(err)
	}
	if inspections.calls != 0 || stored.Status.Phase != stationv1alpha1.MachineAdmitted || stored.Status.NodeJoin == nil || stored.Status.NodeJoin.Phase != "Running" || stored.Status.NodeJoin.Stage != "Install" {
		t.Fatalf("server NodeJoin projection: inspections=%d status=%+v", inspections.calls, stored.Status)
	}
	if stored.Status.Message != "" {
		t.Fatalf("a join that runs keeps the text of one not created: %q", stored.Status.Message)
	}
	join.Status = rlarkv1alpha1.NodeJoinStatus{StagedRunStatus: rlarkv1alpha1.StagedRunStatus{Phase: "Failed", Stage: "Install", Stages: []rlarkv1alpha1.ClusterProvisionStage{{Name: "Tunnel", Message: "up"}, {Name: "Install", Message: "no space left on device"}}}}
	if err := c.Update(ctx, join); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(machine), stored); err != nil {
		t.Fatal(err)
	}
	if stored.Status.Problem != stationv1alpha1.MachineJoinBlocked || stored.Status.Message != "no space left on device" || stored.Status.NodeJoin.Reason != "NodeJoinFailed" {
		t.Fatalf("a failed server join: %+v", stored.Status)
	}
}

func discoveredMachine(number int, admitted bool) *stationv1alpha1.Machine {
	seen := metav1.Now()
	machine := &stationv1alpha1.Machine{
		ObjectMeta: metav1.ObjectMeta{Namespace: "station-system", Name: fmt.Sprintf("lab-48b02d5c9a%02d", number), Generation: 1, CreationTimestamp: metav1.NewTime(time.Unix(int64(1_800_000_000+number), 0))},
		Spec:       stationv1alpha1.MachineSpec{Site: "lab", NodeClass: "s1u", Source: "Discovery"},
		Status:     stationv1alpha1.MachineStatus{Entry: stationv1alpha1.MachineEntry{Address: fmt.Sprintf("192.168.31.%d", 100+number), MAC: fmt.Sprintf("48:b0:2d:5c:9a:%02d", number), HostKeyFingerprint: factoryKey, LastSeen: &seen}},
	}
	if admitted {
		machine.Spec.Admit = &stationv1alpha1.MachineAdmit{ClusterID: "robots", RequestedBy: "alice", RequestedAt: seen}
	}
	return machine
}

func machineRequest(machine *stationv1alpha1.Machine) reconcile.Request {
	return reconcile.Request{NamespacedName: client.ObjectKeyFromObject(machine)}
}

func TestTenMachinesAdmittedAtOnceGetTenNamesAndTenJoins(t *testing.T) {
	ctx := context.Background()
	objects := []client.Object{
		// Two robots are nodes already; the numbers go on from theirs.
		&stationv1alpha1.NodeAdmission{ObjectMeta: metav1.ObjectMeta{Namespace: "agents-robots", Name: "s1u-01-x86"}, Spec: stationv1alpha1.NodeAdmissionSpec{ClusterID: "robots"}},
		&stationv1alpha1.NodeAdmission{ObjectMeta: metav1.ObjectMeta{Namespace: "agents-robots", Name: "s1u-02-x86"}, Spec: stationv1alpha1.NodeAdmissionSpec{ClusterID: "robots"}},
	}
	machines := make([]*stationv1alpha1.Machine, 10)
	for i := range machines {
		machines[i] = discoveredMachine(i, true)
		objects = append(objects, machines[i])
	}
	r, c, inspections := machineFixture(t, objects...)
	for i, machine := range machines {
		inspections.seen[machine.Status.Entry.Address] = MachineInspection{Serial: fmt.Sprintf("17949250306%02d", i), NodeHostKey: fmt.Sprintf("SHA256:node%02d", i)}
	}
	var group sync.WaitGroup
	failures := make(chan error, len(machines))
	for _, machine := range machines {
		group.Add(1)
		go func() {
			defer group.Done()
			if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
				failures <- err
			}
		}()
	}
	group.Wait()
	close(failures)
	for err := range failures {
		t.Fatal(err)
	}

	names := map[string]string{}
	for _, machine := range machines {
		stored := &stationv1alpha1.Machine{}
		if err := c.Get(ctx, client.ObjectKeyFromObject(machine), stored); err != nil {
			t.Fatal(err)
		}
		if stored.Status.Phase != stationv1alpha1.MachineAdmitted || stored.Status.Problem != "" || names[stored.Status.NodeName] != "" {
			t.Fatalf("machine %s: %+v (name taken by %q)", machine.Name, stored.Status, names[stored.Status.NodeName])
		}
		names[stored.Status.NodeName] = machine.Name
		admission := &stationv1alpha1.NodeAdmission{}
		if err := c.Get(ctx, types.NamespacedName{Namespace: "agents-robots", Name: stored.Status.NodeName}, admission); err != nil {
			t.Fatal(err)
		}
		number := strings.TrimSuffix(strings.TrimPrefix(admission.Name, "s1u-"), "-x86")
		if admission.Spec.Serial != stored.Status.Serial || admission.Spec.NodeClass != "s1u" || admission.Spec.Labels["rlark.io/robot-id"] != "s1u-"+number ||
			admission.Spec.Labels["rlark.io/robot-model"] != "s1u" || admission.Spec.Site != "lab" || len(admission.Spec.Taints) != 1 {
			t.Fatalf("admission %s: %+v", admission.Name, admission.Spec)
		}
		operation := &stationv1alpha1.NodeOperation{}
		if err := c.Get(ctx, types.NamespacedName{Namespace: "agents-robots", Name: stored.Status.Operation}, operation); err != nil {
			t.Fatal(err)
		}
		if operation.Spec.Admission != admission.Name || operation.Spec.NodeClass != "s1u" || operation.Spec.SSH.Jump.Address != machine.Status.Entry.Address ||
			operation.Spec.SSH.Jump.HostKeyFingerprint != factoryKey || operation.Spec.SSH.HostKeyFingerprint != stored.Status.NodeHostKeyFingerprint || operation.Labels[stationv1alpha1.MachineLabel] != machine.Name {
			t.Fatalf("operation %s: %+v", operation.Name, operation.Spec)
		}
	}
	for number := 3; number <= 12; number++ {
		if names[fmt.Sprintf("s1u-%02d-x86", number)] == "" {
			t.Fatalf("the ten machines took %v, not s1u-03-x86 to s1u-12-x86", names)
		}
	}
}

func TestAMachineAdmittedAgainIsTheNodeItWas(t *testing.T) {
	ctx := context.Background()
	machine := discoveredMachine(1, true)
	r, c, inspections := machineFixture(t, machine,
		&stationv1alpha1.NodeAdmission{ObjectMeta: metav1.ObjectMeta{Namespace: "agents-robots", Name: "s1u-07-x86"}, Spec: stationv1alpha1.NodeAdmissionSpec{ClusterID: "robots", Serial: "1794925030610"}})
	inspections.seen[machine.Status.Entry.Address] = MachineInspection{Serial: "1794925030610", NodeHostKey: "SHA256:node"}
	if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
		t.Fatal(err)
	}
	stored := &stationv1alpha1.Machine{}
	_ = c.Get(ctx, client.ObjectKeyFromObject(machine), stored)
	admissions := &stationv1alpha1.NodeAdmissionList{}
	_ = c.List(ctx, admissions)
	if stored.Status.NodeName != "s1u-07-x86" || stored.Status.Operation != "join-s1u-07-x86-1" || len(admissions.Items) != 1 {
		t.Fatalf("the name bound to the serial: %+v, %d admissions", stored.Status, len(admissions.Items))
	}
}

func TestAMachineTakesTheNumberItWasAdmittedWithOrSaysThatItIsTaken(t *testing.T) {
	ctx := context.Background()
	number := int32(336)
	first, second := discoveredMachine(1, true), discoveredMachine(2, true)
	first.Spec.Admit.Number, second.Spec.Admit.Number = &number, &number
	r, c, inspections := machineFixture(t, first, second)
	for i, machine := range []*stationv1alpha1.Machine{first, second} {
		inspections.seen[machine.Status.Entry.Address] = MachineInspection{Serial: fmt.Sprintf("17949250306%02d", i), NodeHostKey: "SHA256:node"}
		if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
			t.Fatal(err)
		}
	}
	stored := &stationv1alpha1.Machine{}
	_ = c.Get(ctx, client.ObjectKeyFromObject(first), stored)
	admission := &stationv1alpha1.NodeAdmission{}
	if err := c.Get(ctx, types.NamespacedName{Namespace: "agents-robots", Name: "s1u-336-x86"}, admission); err != nil || stored.Status.NodeName != "s1u-336-x86" ||
		admission.Spec.Serial != "1794925030600" || admission.Spec.Labels["rlark.io/robot-id"] != "s1u-336" {
		t.Fatalf("the machine admitted as 336: %+v %+v %v", stored.Status, admission.Spec, err)
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(second), stored)
	if stored.Status.Phase != stationv1alpha1.MachineDiscovered || stored.Status.Problem != stationv1alpha1.MachineNumberTaken || stored.Status.NodeName != "" {
		t.Fatalf("a machine admitted with a taken number: %+v", stored.Status)
	}
	// Admitted again with another number, it joins.
	other := int32(291)
	stored.Spec.Admit.Number, stored.Spec.Admit.RequestedAt = &other, metav1.NewTime(time.Now().Add(time.Minute))
	if err := c.Update(ctx, stored); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, machineRequest(second)); err != nil {
		t.Fatal(err)
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(second), stored)
	if stored.Status.NodeName != "s1u-291-x86" || stored.Status.Problem != "" {
		t.Fatalf("the machine admitted again with a free number: %+v", stored.Status)
	}
	// The machine of a serial that has a name keeps it.
	again := discoveredMachine(3, true)
	again.Spec.Admit.Number = &other
	inspections.seen[again.Status.Entry.Address] = MachineInspection{Serial: "1794925030600", NodeHostKey: "SHA256:node"}
	if err := c.Delete(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := c.Create(ctx, again); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, machineRequest(again)); err != nil {
		t.Fatal(err)
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(again), stored)
	if stored.Status.Problem != stationv1alpha1.MachineNumberTaken || !strings.Contains(stored.Status.Message, "s1u-336-x86 already") {
		t.Fatalf("a named machine admitted with another number: %+v", stored.Status)
	}
}

func TestAMachineIsNumberedByItsBodysSerial(t *testing.T) {
	ctx := context.Background()
	first, copied, unread := discoveredMachine(1, true), discoveredMachine(2, true), discoveredMachine(3, true)
	r, c, inspections := machineFixture(t, first, copied, unread)
	class := &stationv1alpha1.NodeClass{}
	if err := c.Get(ctx, types.NamespacedName{Name: "s1u"}, class); err != nil {
		t.Fatal(err)
	}
	class.Spec.Naming.BodySerial = &stationv1alpha1.NodeClassBodySerial{File: "/etc/robot.yaml", Key: "serial_number"}
	if err := c.Update(ctx, class); err != nil {
		t.Fatal(err)
	}
	for i, want := range []struct {
		machine               *stationv1alpha1.Machine
		serial, node, problem string
	}{
		{first, "XCSU21TGA002000014", "s1u-14-x86", ""},
		// Another robot whose body SN shares the last three digits gets a -2 suffix (displayed as /2).
		{copied, "XCSU21TGA002000014", "s1u-14-x86-2", ""},
		{unread, "", "", stationv1alpha1.MachineBodySerialUnreadable},
	} {
		inspections.seen[want.machine.Status.Entry.Address] = MachineInspection{Serial: fmt.Sprintf("17949250306%02d", i), BodySerial: want.serial, NodeHostKey: "SHA256:node"}
		if _, err := r.Reconcile(ctx, machineRequest(want.machine)); err != nil {
			t.Fatal(err)
		}
		stored := &stationv1alpha1.Machine{}
		_ = c.Get(ctx, client.ObjectKeyFromObject(want.machine), stored)
		if stored.Status.NodeName != want.node || stored.Status.Problem != want.problem || stored.Status.BodySerial != want.serial {
			t.Fatalf("body serial %q: %+v", want.serial, stored.Status)
		}
	}
	// The number an administrator gives goes before the SN that is missing.
	number, stored := int32(291), &stationv1alpha1.Machine{}
	_ = c.Get(ctx, client.ObjectKeyFromObject(unread), stored)
	stored.Spec.Admit.Number, stored.Spec.Admit.RequestedAt = &number, metav1.NewTime(time.Now().Add(time.Minute))
	if err := c.Update(ctx, stored); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, machineRequest(unread)); err != nil {
		t.Fatal(err)
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(unread), stored)
	if stored.Status.NodeName != "s1u-291-x86" || stored.Status.Problem != "" {
		t.Fatalf("the machine admitted with a number: %+v", stored.Status)
	}
}

func TestAMachineItsVendorHoldsJoinsWithItsTunnelAlone(t *testing.T) {
	ctx := context.Background()
	machine := discoveredMachine(1, true)
	machine.Spec.Admit.Holder = stationv1alpha1.RobotHeldVendor
	r, c, inspections := machineFixture(t, machine)
	inspections.seen[machine.Status.Entry.Address] = MachineInspection{Serial: "1794925030600", NodeHostKey: "SHA256:node"}
	if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
		t.Fatal(err)
	}
	stored, admission, operation := &stationv1alpha1.Machine{}, &stationv1alpha1.NodeAdmission{}, &stationv1alpha1.NodeOperation{}
	_ = c.Get(ctx, client.ObjectKeyFromObject(machine), stored)
	_ = c.Get(ctx, types.NamespacedName{Namespace: "agents-robots", Name: "s1u-01-x86"}, admission)
	if err := c.Get(ctx, types.NamespacedName{Namespace: "agents-robots", Name: stored.Status.Operation}, operation); err != nil {
		t.Fatal(err)
	}
	stages := stageNames(kindOf(operation))
	if operation.Spec.Holder != stationv1alpha1.RobotHeldVendor || stages[len(stages)-1] != "Install" || admission.Spec.Labels[stationv1alpha1.RobotHolderLabel] != stationv1alpha1.RobotHeldVendor ||
		!strings.Contains(admission.Annotations[stationv1alpha1.MachineOwnLabelsAnnotation], stationv1alpha1.RobotHolderLabel) {
		t.Fatalf("the join of a machine its vendor holds: %+v %v %+v", operation.Spec, stages, admission)
	}
	operation.Status.Phase = "Succeeded"
	if err := c.Status().Update(ctx, operation); err != nil {
		t.Fatal(err)
	}
	// Joined, it is left alone: it still shows its factory key and has no kubelet to say what node it is.
	calls := inspections.calls
	for range 3 {
		if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
			t.Fatal(err)
		}
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(machine), stored)
	if stored.Status.Phase != stationv1alpha1.MachineJoined || stored.Status.NodeName != "s1u-01-x86" || inspections.calls != calls {
		t.Fatalf("a joined machine its vendor holds: %+v, %d inspections", stored.Status, inspections.calls-calls)
	}
}

func TestARobotPassesBetweenItsVendorAndRLark(t *testing.T) {
	ctx := context.Background()
	machine := discoveredMachine(1, true)
	machine.Spec.Admit.Holder = stationv1alpha1.RobotHeldVendor
	r, c, inspections := machineFixture(t, machine)
	inspections.seen[machine.Status.Entry.Address] = MachineInspection{Serial: "1794925030600", NodeHostKey: "SHA256:node"}
	stored, admission, operation := &stationv1alpha1.Machine{}, &stationv1alpha1.NodeAdmission{}, &stationv1alpha1.NodeOperation{}
	step := func() {
		t.Helper()
		if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
			t.Fatal(err)
		}
		if err := c.Get(ctx, client.ObjectKeyFromObject(machine), stored); err != nil {
			t.Fatal(err)
		}
		operation = &stationv1alpha1.NodeOperation{}
		if err := c.Get(ctx, types.NamespacedName{Namespace: "agents-robots", Name: stored.Status.Operation}, operation); err != nil {
			t.Fatal(err)
		}
		if err := c.Get(ctx, types.NamespacedName{Namespace: "agents-robots", Name: "s1u-01-x86"}, admission); err != nil {
			t.Fatal(err)
		}
	}
	finish := func(phase string) {
		t.Helper()
		operation.Status.Phase = phase
		if phase == "Blocked" {
			operation.Status.Conditions = []metav1.Condition{{Type: "Progressing", Status: metav1.ConditionFalse, Reason: "VendorBusy", LastTransitionTime: metav1.Now()}}
		}
		if err := c.Status().Update(ctx, operation); err != nil {
			t.Fatal(err)
		}
		step()
	}
	ask := func(holder string) {
		t.Helper()
		stored.Spec.Admit.Holder = holder
		stored.Generation++
		if err := c.Update(ctx, stored); err != nil {
			t.Fatal(err)
		}
		step()
	}
	step()
	finish("Succeeded")
	// Asked to be RLark's, it is joined for it, and stays its vendor's until the vendor's software lets go.
	ask(stationv1alpha1.RobotHeldRLark)
	if stages := stageNames(kindOf(operation)); operation.Spec.Action != "Join" || operation.Spec.Holder != stationv1alpha1.RobotHeldRLark || stages[0] != "Idle" || slices.Contains(stages, "RotateEntryHostKey") ||
		admission.Spec.Labels[stationv1alpha1.RobotHolderLabel] != stationv1alpha1.RobotHeldVendor {
		t.Fatalf("the takeover: %+v %v", operation.Spec, admission.Spec.Labels)
	}
	// Its vendor's software did not let go: asked again, it begins again.
	finish("Blocked")
	if stored.Status.Problem != stationv1alpha1.MachineJoinBlocked {
		t.Fatalf("a takeover that stopped: %+v", stored.Status)
	}
	before := operation.Name
	ask(stationv1alpha1.RobotHeldRLark)
	if operation.Name == before || operation.Spec.Holder != stationv1alpha1.RobotHeldRLark {
		t.Fatalf("asked again: %s", operation.Name)
	}
	if err := setRobotHolder(ctx, r.Reader, r.Client, client.ObjectKeyFromObject(admission), stationv1alpha1.RobotHeldRLark); err != nil {
		t.Fatal(err)
	}
	finish("Succeeded")
	calls := inspections.calls
	step()
	if stored.Status.Phase != stationv1alpha1.MachineJoined || operation.Spec.Holder != stationv1alpha1.RobotHeldRLark || inspections.calls != calls {
		t.Fatalf("a robot RLark holds: %+v", stored.Status)
	}
	// Asked to be its vendor's again, it is returned, and is RLark's until that is done.
	ask(stationv1alpha1.RobotHeldVendor)
	if stages := stageNames(kindOf(operation)); operation.Spec.Action != "Return" || operation.Spec.SSH == nil || admission.Spec.Labels[stationv1alpha1.RobotHolderLabel] != stationv1alpha1.RobotHeldRLark ||
		slices.Contains(stages, "PowerOff") {
		t.Fatalf("the return: %+v %v", operation.Spec, admission.Spec.Labels)
	}
	if err := updateRobotAdmission(ctx, r.Reader, r.Client, client.ObjectKeyFromObject(admission), vendorKeepsComponents); err != nil {
		t.Fatal(err)
	}
	finish("Succeeded")
	// It kept its components: taken over again they are only started.
	ask(stationv1alpha1.RobotHeldRLark)
	if stages := stageNames(kindOf(operation)); stages[0] != "Resume" || slices.Contains(stages, "Install") {
		t.Fatalf("a takeover of a robot that kept its components: %v", stages)
	}
}

func TestAMachineNoClassRecognisesJoinsUnderTheKeyItWasAdmittedWith(t *testing.T) {
	ctx := context.Background()
	scanned := "SHA256:" + strings.Repeat("s", 43)
	machine := discoveredMachine(1, true)
	machine.Spec.NodeClass, machine.Status.Entry.HostKeyFingerprint = "", "SHA256:"+strings.Repeat("o", 43)
	machine.Spec.Admit.NodeClass, machine.Spec.Admit.HostKeyFingerprint = "s1u", scanned
	r, c, inspections := machineFixture(t, machine)
	inspections.seen[machine.Status.Entry.Address] = MachineInspection{Serial: "1794925030610", NodeHostKey: "SHA256:node"}
	if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
		t.Fatal(err)
	}
	stored := &stationv1alpha1.Machine{}
	_ = c.Get(ctx, client.ObjectKeyFromObject(machine), stored)
	if inspections.calls != 0 || stored.Status.Problem != stationv1alpha1.MachineHostKeyChanged {
		t.Fatalf("a machine that shows another key was logged in to %d times: %+v", inspections.calls, stored.Status)
	}
	stored.Status.Entry.HostKeyFingerprint = scanned
	if err := c.Status().Update(ctx, stored); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
		t.Fatal(err)
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(machine), stored)
	operation := &stationv1alpha1.NodeOperation{}
	if err := c.Get(ctx, types.NamespacedName{Namespace: "agents-robots", Name: stored.Status.Operation}, operation); err != nil || stored.Status.NodeName != "s1u-01-x86" || operation.Spec.SSH.Jump.HostKeyFingerprint != scanned {
		t.Fatalf("the join under the admitted key: %+v %+v %v", stored.Status, operation.Spec, err)
	}
}

func TestAMachineNoClassRecognisesThatRefusedThePasswordIsNotOfferedItAgain(t *testing.T) {
	ctx := context.Background()
	machine := discoveredMachine(1, true)
	machine.Spec.NodeClass, machine.Spec.Admit.NodeClass, machine.Spec.Admit.HostKeyFingerprint = "", "s1u", factoryKey
	r, c, inspections := machineFixture(t, machine)
	now := time.Now()
	r.Now = func() time.Time { return now }
	inspections.refused[machine.Status.Entry.Address] = ErrSSHCredentialRejected
	for range 3 {
		if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
			t.Fatal(err)
		}
		now = now.Add(machineInspectEvery)
	}
	stored := &stationv1alpha1.Machine{}
	_ = c.Get(ctx, client.ObjectKeyFromObject(machine), stored)
	if inspections.calls != 1 || stored.Status.Problem != stationv1alpha1.MachineCredentialRejected {
		t.Fatalf("logged in to %d times: %+v", inspections.calls, stored.Status)
	}
	// Admitted anew, it is tried again.
	stored.Spec.Admit.RequestedAt = metav1.NewTime(now)
	if err := c.Update(ctx, stored); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil || inspections.calls != 2 {
		t.Fatalf("admitted anew, logged in to %d times: %v", inspections.calls, err)
	}
}

func TestRejoinOfAMachineNoClassRecognisesUsesTheKeyItWasAdmittedWith(t *testing.T) {
	ctx := context.Background()
	admitted, seen := "SHA256:"+strings.Repeat("s", 43), "SHA256:"+strings.Repeat("x", 43)
	for _, test := range []struct{ own, want string }{{"", admitted}, {"SHA256:own", "SHA256:own"}} {
		machine := discoveredMachine(8, true)
		machine.Spec.NodeClass, machine.Spec.Admit.NodeClass, machine.Spec.Admit.HostKeyFingerprint = "", "s1u", admitted
		machine.Spec.RejoinRequestID = "retry-001"
		// A scan has seen another key at its hardware address since it joined.
		machine.Status.Entry.HostKeyFingerprint = seen
		machine.Status.Phase, machine.Status.ClusterID, machine.Status.NodeName, machine.Status.Serial = stationv1alpha1.MachineJoined, "robots", "s1u-07-x86", "1794925030610"
		admission := &stationv1alpha1.NodeAdmission{ObjectMeta: metav1.ObjectMeta{Namespace: "agents-robots", Name: "s1u-07-x86", Annotations: map[string]string{stationv1alpha1.EntryHostKeyAnnotation: test.own}}, Spec: stationv1alpha1.NodeAdmissionSpec{
			ClusterID: "robots", Serial: machine.Status.Serial, NodeClass: "s1u", Machine: &stationv1alpha1.NodeMachine{Category: stationv1alpha1.MachineCategoryRobot, Model: "s1u"},
		}}
		enrollment := &stationv1alpha1.NetworkEnrollment{ObjectMeta: metav1.ObjectMeta{Namespace: "agents-robots", Name: "s1u-07-x86"}, Spec: stationv1alpha1.NetworkEnrollmentSpec{ClusterID: "robots", NodeUID: "node-uid"}}
		r, c, inspections := machineFixture(t, machine, admission, enrollment)
		if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
			t.Fatal(err)
		}
		stored, operation := &stationv1alpha1.Machine{}, &stationv1alpha1.NodeOperation{}
		_ = c.Get(ctx, client.ObjectKeyFromObject(machine), stored)
		if err := c.Get(ctx, types.NamespacedName{Namespace: "agents-robots", Name: stored.Status.Operation}, operation); err != nil || operation.Spec.SSH.Jump.HostKeyFingerprint != test.want || inspections.calls != 0 {
			t.Fatalf("own key %q: the rejoin logs in by %+v: %v", test.own, operation.Spec, err)
		}
		// The machine shows the other key: the join stops. Admitted anew with that key, it rejoins by it.
		operation.Status.Phase = "Blocked"
		operation.Status.Conditions = []metav1.Condition{{Type: "Progressing", Status: metav1.ConditionFalse, Reason: stationv1alpha1.MachineHostKeyChanged, LastTransitionTime: metav1.Now()}}
		if err := c.Status().Update(ctx, operation); err != nil {
			t.Fatal(err)
		}
		if test.own != "" {
			continue
		}
		stored.Status.Entry.HostKeyFingerprint = seen
		if err := c.Status().Update(ctx, stored); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
			t.Fatal(err)
		}
		_ = c.Get(ctx, client.ObjectKeyFromObject(machine), stored)
		if stored.Status.Problem != stationv1alpha1.MachineHostKeyChanged || stored.Status.Phase != stationv1alpha1.MachineAdmitted || stored.Status.Entry.HostKeyFingerprint != seen {
			t.Fatalf("a rejoin stopped at another key: %+v", stored.Status)
		}
		stored.Spec.Admit.HostKeyFingerprint, stored.Spec.RejoinRequestID = seen, "retry-002"
		if err := c.Update(ctx, stored); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
			t.Fatal(err)
		}
		_ = c.Get(ctx, client.ObjectKeyFromObject(machine), stored)
		if err := c.Get(ctx, types.NamespacedName{Namespace: "agents-robots", Name: stored.Status.Operation}, operation); err != nil || operation.Spec.SSH.Jump.HostKeyFingerprint != seen {
			t.Fatalf("admitted anew, the rejoin logs in by %+v: %v", operation.Spec, err)
		}
	}
}

func TestJoinedMachineRejoinUsesItsExistingAdmissionAndClassCredentials(t *testing.T) {
	ctx := context.Background()
	machine := discoveredMachine(8, false)
	machine.Spec.Admit = &stationv1alpha1.MachineAdmit{ClusterID: "robots", Type: stationv1alpha1.MachineCategoryRobot, NodeClass: "s1u", Model: "s1u", RequestedBy: "alice", RequestedAt: metav1.Now()}
	machine.Spec.RejoinRequestID = "retry-001"
	machine.Status.Phase, machine.Status.ClusterID, machine.Status.NodeName, machine.Status.Serial, machine.Status.NodeHostKeyFingerprint = stationv1alpha1.MachineJoined, "robots", "s1u-07-x86", "1794925030610", "SHA256:node"
	entry := machine.Status.Entry
	admission := &stationv1alpha1.NodeAdmission{ObjectMeta: metav1.ObjectMeta{Namespace: "agents-robots", Name: "s1u-07-x86", Annotations: map[string]string{stationv1alpha1.EntryHostKeyAnnotation: "SHA256:entry-own"}}, Spec: stationv1alpha1.NodeAdmissionSpec{
		ClusterID: "robots", Serial: machine.Status.Serial, NodeClass: "s1u", Machine: &stationv1alpha1.NodeMachine{Category: stationv1alpha1.MachineCategoryRobot, Model: "s1u"},
	}}
	enrollment := &stationv1alpha1.NetworkEnrollment{ObjectMeta: metav1.ObjectMeta{Namespace: "agents-robots", Name: "s1u-07-x86"}, Spec: stationv1alpha1.NetworkEnrollmentSpec{ClusterID: "robots", NodeUID: "node-uid"}}
	r, c, _ := machineFixture(t, machine, admission, enrollment)
	if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
		t.Fatal(err)
	}
	stored := &stationv1alpha1.Machine{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(machine), stored); err != nil {
		t.Fatal(err)
	}
	if stored.Status.RejoinRequestID != "retry-001" || stored.Status.Phase != stationv1alpha1.MachineAdmitted || stored.Status.Operation == "" {
		t.Fatalf("rejoin was not started: %+v", stored.Status)
	}
	operation := &stationv1alpha1.NodeOperation{}
	if err := c.Get(ctx, types.NamespacedName{Namespace: "agents-robots", Name: stored.Status.Operation}, operation); err != nil {
		t.Fatal(err)
	}
	if operation.Spec.Action != "Join" || operation.Spec.NodeName != admission.Name || operation.Spec.NodeUID != "node-uid" || operation.Spec.Admission != admission.Name || operation.Spec.NodeClass != "s1u" || operation.Spec.SSH == nil || operation.Spec.SSH.HostKeyFingerprint != stored.Status.NodeHostKeyFingerprint || operation.Spec.SSH.Jump.Address != entry.Address || operation.Annotations[stationv1alpha1.MachineRequestAnnotation] != "1" {
		t.Fatalf("rejoin operation did not use the existing node and class credentials: %+v", operation.Spec)
	}
	after := &stationv1alpha1.NodeAdmission{}
	if err := c.Get(ctx, client.ObjectKeyFromObject(admission), after); err != nil {
		t.Fatal(err)
	}
	if after.Spec.Serial != admission.Spec.Serial || after.Spec.ClusterID != admission.Spec.ClusterID || after.Spec.NodeClass != admission.Spec.NodeClass {
		t.Fatalf("existing NodeAdmission changed: %+v", after.Spec)
	}
	operation.Status.Phase = "Blocked"
	operation.Status.Conditions = []metav1.Condition{{Type: "Progressing", Status: metav1.ConditionFalse, Reason: stationv1alpha1.MachineNodeUnreachable, Message: "the computer behind the entry device did not answer", LastTransitionTime: metav1.Now()}}
	if err := c.Status().Update(ctx, operation); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(machine), stored); err != nil {
		t.Fatal(err)
	}
	if stored.Status.Problem != stationv1alpha1.MachineNodeUnreachable || !strings.Contains(stored.Status.Message, "did not answer") {
		t.Fatalf("rejoin failure was not projected with a concrete reason: %+v", stored.Status)
	}
	failedOperation := stored.Status.Operation
	stored.Spec.RejoinRequestID, stored.Spec.RejoinRequestedBy = "retry-002", "alice"
	if err := c.Update(ctx, stored); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(machine), stored); err != nil {
		t.Fatal(err)
	}
	if stored.Status.RejoinRequestID != "retry-002" || stored.Status.Operation == failedOperation || stored.Status.Problem != "" {
		t.Fatalf("a new request did not retry the stopped rejoin: %+v", stored.Status)
	}
	if err := c.Get(ctx, types.NamespacedName{Namespace: "agents-robots", Name: failedOperation}, operation); err != nil || operation.Status.Phase != "Blocked" {
		t.Fatalf("the previous failed NodeOperation was not preserved: operation=%+v err=%v", operation.Status, err)
	}
	// That rejoin stops too; a change of hands asked after it is an operation of its own.
	retried := stored.Status.Operation
	if err := c.Get(ctx, types.NamespacedName{Namespace: "agents-robots", Name: retried}, operation); err != nil {
		t.Fatal(err)
	}
	operation.Status.Phase = "Blocked"
	if err := c.Status().Update(ctx, operation); err != nil {
		t.Fatal(err)
	}
	stored.Spec.Admit.Holder, stored.Spec.Admit.Offline = stationv1alpha1.RobotHeldVendor, true
	stored.Generation++
	if err := c.Update(ctx, stored); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(machine), stored); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, types.NamespacedName{Namespace: "agents-robots", Name: stored.Status.Operation}, operation); err != nil ||
		stored.Status.Operation == retried || strings.HasPrefix(operation.Spec.RequestID, "rejoin-") || operation.Spec.Holder != stationv1alpha1.RobotHeldVendor {
		t.Fatalf("a change of hands after a stopped rejoin: %+v %+v %v", stored.Status, operation.Spec, err)
	}
}

func TestARejoinThatCannotStartMakesNoOperation(t *testing.T) {
	ctx := context.Background()
	running := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Namespace: "agents-robots", Name: "running"}, Status: stationv1alpha1.NodeOperationStatus{Phase: stationv1alpha1.NodeOperationRunning}}
	enrollment := &stationv1alpha1.NetworkEnrollment{ObjectMeta: metav1.ObjectMeta{Namespace: "agents-robots", Name: "s1u-07-x86"}, Spec: stationv1alpha1.NetworkEnrollmentSpec{ClusterID: "robots", NodeUID: "node-uid"}}
	for name, test := range map[string]struct {
		phase   stationv1alpha1.MachinePhase
		records []client.Object
	}{
		"beside a join that runs":          {stationv1alpha1.MachineAdmitted, []client.Object{enrollment}},
		"of a machine that is no node":     {stationv1alpha1.MachineDiscovered, []client.Object{enrollment}},
		"of a node no record names an UID": {stationv1alpha1.MachineJoined, nil},
	} {
		machine := discoveredMachine(8, true)
		machine.Spec.RejoinRequestID = "retry-002"
		machine.Status.Phase, machine.Status.ClusterID, machine.Status.NodeName = test.phase, "robots", "s1u-07-x86"
		machine.Status.Operation, machine.Status.RejoinRequestID = running.Name, "retry-001"
		admission := &stationv1alpha1.NodeAdmission{ObjectMeta: metav1.ObjectMeta{Namespace: "agents-robots", Name: "s1u-07-x86"}, Spec: stationv1alpha1.NodeAdmissionSpec{ClusterID: "robots"}}
		r, c, _ := machineFixture(t, append(test.records, machine, admission, running)...)
		if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
			t.Fatal(err)
		}
		stored, operations := &stationv1alpha1.Machine{}, &stationv1alpha1.NodeOperationList{}
		_ = c.Get(ctx, client.ObjectKeyFromObject(machine), stored)
		_ = c.List(ctx, operations)
		if stored.Status.Problem != stationv1alpha1.MachineJoinBlocked || stored.Status.Phase != test.phase || len(operations.Items) != 1 {
			t.Errorf("a rejoin %s: %+v, %d operations", name, stored.Status, len(operations.Items))
		}
	}
}

func TestAMachineWhoseNodeWasRemovedCanBeAdmittedAgain(t *testing.T) {
	ctx := context.Background()
	machine := discoveredMachine(1, false)
	inspected := metav1.Now()
	machine.Status.Phase, machine.Status.Serial, machine.Status.ClusterID, machine.Status.NodeName, machine.Status.Operation, machine.Status.InspectedAt =
		stationv1alpha1.MachineJoined, "1794925030610", "robots", "s1u-07-x86", "join-s1u-07-x86-1", &inspected
	// The Remove operation forgot the machine's key on the admission, as releaseAdmission does.
	admission := &stationv1alpha1.NodeAdmission{ObjectMeta: metav1.ObjectMeta{Namespace: "agents-robots", Name: "s1u-07-x86", Annotations: map[string]string{RemovedNodeAnnotation: "node-uid"}},
		Spec: stationv1alpha1.NodeAdmissionSpec{ClusterID: "robots", Serial: "1794925030610"}}
	r, c, inspections := machineFixture(t, machine, admission, discoveredMachine(2, false))
	inspections.seen[machine.Status.Entry.Address] = MachineInspection{Serial: "1794925030610", NodeHostKey: "SHA256:node"}

	requests := r.ofAdmission(ctx, admission)
	if len(requests) != 1 || requests[0] != machineRequest(machine) {
		t.Fatalf("the removed node's admission wakes %v, not its machine", requests)
	}
	if _, err := r.Reconcile(ctx, requests[0]); err != nil {
		t.Fatal(err)
	}
	stored := &stationv1alpha1.Machine{}
	_ = c.Get(ctx, client.ObjectKeyFromObject(machine), stored)
	if got := stored.Status; got.Phase != stationv1alpha1.MachineDiscovered || got.Problem != "" || got.ClusterID != "" || got.NodeName != "" || got.Operation != "" {
		t.Fatalf("a machine whose node was removed: %+v", got)
	}
}

func TestTwoMachinesWithOneSerial(t *testing.T) {
	ctx := context.Background()
	first, second := discoveredMachine(1, false), discoveredMachine(2, true)
	r, c, inspections := machineFixture(t, first, second)
	inspections.seen[first.Status.Entry.Address] = MachineInspection{Serial: "1794925030610", NodeHostKey: "SHA256:a"}
	inspections.seen[second.Status.Entry.Address] = MachineInspection{Serial: "1794925030610", NodeHostKey: "SHA256:b"}
	for _, machine := range []*stationv1alpha1.Machine{first, second} {
		if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
			t.Fatal(err)
		}
	}
	stored := &stationv1alpha1.Machine{}
	_ = c.Get(ctx, client.ObjectKeyFromObject(second), stored)
	operations := &stationv1alpha1.NodeOperationList{}
	_ = c.List(ctx, operations)
	if stored.Status.Problem != stationv1alpha1.MachineDuplicateSerial || stored.Status.Phase != stationv1alpha1.MachineDiscovered || len(operations.Items) != 0 {
		t.Fatalf("the later of two machines on the network with one serial is not admitted: %+v, %d operations", stored.Status, len(operations.Items))
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(first), stored)
	if stored.Status.Problem != "" || stored.Status.Serial != "1794925030610" {
		t.Fatalf("the earlier one: %+v", stored.Status)
	}

	// The same machine seen through another network adapter, the first one gone: it is that machine.
	_ = c.Get(ctx, client.ObjectKeyFromObject(first), stored)
	long := metav1.NewTime(time.Now().Add(-time.Hour))
	stored.Status.Entry.LastSeen = &long
	_ = c.Status().Update(ctx, stored)
	if _, err := r.Reconcile(ctx, machineRequest(second)); err != nil {
		t.Fatal(err)
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(second), stored)
	if err := c.Get(ctx, client.ObjectKeyFromObject(first), &stationv1alpha1.Machine{}); err == nil || stored.Status.Phase != stationv1alpha1.MachineAdmitted || stored.Status.NodeName != "s1u-01-x86" {
		t.Fatalf("the machine takes the place of its earlier sighting: %+v, earlier one %v", stored.Status, err)
	}
}

func TestAMachineSaysHowItsJoinGoesAndWhatIsWrongWithIt(t *testing.T) {
	ctx := context.Background()
	machine, refusing, joined := discoveredMachine(1, true), discoveredMachine(2, false), discoveredMachine(3, false)
	r, c, inspections := machineFixture(t, machine, refusing, joined,
		&stationv1alpha1.NodeAdmission{ObjectMeta: metav1.ObjectMeta{Namespace: "agents-robots", Name: "s1u-02-x86"}, Spec: stationv1alpha1.NodeAdmissionSpec{ClusterID: "robots"}})
	inspections.seen[machine.Status.Entry.Address] = MachineInspection{Serial: "A", NodeHostKey: "SHA256:a"}
	inspections.refused[refusing.Status.Entry.Address] = fmt.Errorf("jump host: %w", ErrSSHCredentialRejected)
	// The third is a node already, from before machines were discovered; its entry device shows the factory's key.
	inspections.seen[joined.Status.Entry.Address] = MachineInspection{Serial: "C", NodeHostKey: "SHA256:c", NodeName: "s1u-02-x86"}
	status := func(of *stationv1alpha1.Machine) stationv1alpha1.MachineStatus {
		t.Helper()
		if _, err := r.Reconcile(ctx, machineRequest(of)); err != nil {
			t.Fatal(err)
		}
		stored := &stationv1alpha1.Machine{}
		if err := c.Get(ctx, client.ObjectKeyFromObject(of), stored); err != nil {
			t.Fatal(err)
		}
		return stored.Status
	}

	if got := status(refusing); got.Phase != stationv1alpha1.MachineDiscovered || got.Problem != stationv1alpha1.MachineCredentialRejected {
		t.Fatalf("a machine that refuses its class's account: %+v", got)
	}
	// It is not asked again at every sighting.
	before := inspections.calls
	if status(refusing); inspections.calls != before {
		t.Fatal("a refused account was tried again within the same five minutes")
	}

	adopted := status(joined)
	bound := &stationv1alpha1.NodeAdmission{}
	_ = c.Get(ctx, types.NamespacedName{Namespace: "agents-robots", Name: "s1u-02-x86"}, bound)
	if adopted.Phase != stationv1alpha1.MachineAdmitted || adopted.NodeName != "s1u-02-x86" || adopted.Operation != "join-s1u-02-x86-1" || bound.Spec.Serial != "C" {
		t.Fatalf("a node whose entry device still shows the factory's key gets a join that rotates it: %+v, admission serial %q", adopted, bound.Spec.Serial)
	}

	admitted := status(machine)
	operation := &stationv1alpha1.NodeOperation{}
	key := types.NamespacedName{Namespace: "agents-robots", Name: admitted.Operation}
	if err := c.Get(ctx, key, operation); err != nil {
		t.Fatal(err)
	}
	operation.Status.Phase = "Blocked"
	operation.Status.Conditions = []metav1.Condition{{Type: "Progressing", Status: metav1.ConditionFalse, Reason: stationv1alpha1.MachineCredentialRejected, Message: "Node operation stage Preflight could not log in to the machine", LastTransitionTime: metav1.Now()}}
	_ = c.Status().Update(ctx, operation)
	if got := status(machine); got.Phase != stationv1alpha1.MachineAdmitted || got.Problem != stationv1alpha1.MachineCredentialRejected || !strings.Contains(got.Message, "Preflight") {
		t.Fatalf("a join that stopped at a refused account: %+v", got)
	}
	// Admitted again: the stopped join gives way to a new one.
	stored := &stationv1alpha1.Machine{}
	_ = c.Get(ctx, client.ObjectKeyFromObject(machine), stored)
	stored.Generation = 2
	stored.Spec.Admit.RequestedAt = metav1.NewTime(time.Now().Add(time.Minute))
	_ = c.Update(ctx, stored)
	if got := status(machine); got.Operation != "join-s1u-01-x86-2" || got.Problem != "" {
		t.Fatalf("a new request starts a new join: %+v", got)
	}
	if err := c.Get(ctx, key, operation); err == nil && operation.DeletionTimestamp == nil {
		t.Fatal("the stopped operation is still there")
	}

	_ = c.Get(ctx, types.NamespacedName{Namespace: "agents-robots", Name: "join-s1u-01-x86-2"}, operation)
	operation.Status.Phase = "Succeeded"
	_ = c.Status().Update(ctx, operation)
	admission := &stationv1alpha1.NodeAdmission{}
	_ = c.Get(ctx, types.NamespacedName{Namespace: "agents-robots", Name: "s1u-01-x86"}, admission)
	admission.Annotations[stationv1alpha1.EntryHostKeyAnnotation] = "SHA256:its-own"
	_ = c.Update(ctx, admission)
	if got := status(machine); got.Phase != stationv1alpha1.MachineJoined || got.Entry.HostKeyFingerprint != "SHA256:its-own" {
		t.Fatalf("a machine whose join succeeded: %+v", got)
	}

	// Written over with the factory's key, it is still known by the key its admission records: looked at, it
	// shows that key and stays joined. One already turned away for showing that key comes back.
	address := machine.Status.Entry.Address
	inspections.seen[address] = MachineInspection{Serial: "A", NodeHostKey: "SHA256:a", NodeName: "s1u-01-x86"}
	inspections.refused[address] = &sshlogin.HostKeyMismatchError{Received: "SHA256:its-own"}
	for _, phase := range []stationv1alpha1.MachinePhase{stationv1alpha1.MachineJoined, stationv1alpha1.MachineDiscovered} {
		_ = c.Get(ctx, client.ObjectKeyFromObject(machine), stored)
		stored.Status.Phase, stored.Status.Entry.HostKeyFingerprint, stored.Status.InspectedAt = phase, factoryKey, nil
		if phase == stationv1alpha1.MachineDiscovered {
			stored.Status.Problem, stored.Status.InspectedAt = stationv1alpha1.MachineHostKeyChanged, &metav1.Time{Time: time.Now()}
			delete(inspections.refused, address)
		}
		_ = c.Status().Update(ctx, stored)
		if got := status(machine); got.Phase != stationv1alpha1.MachineJoined || got.Problem != "" || got.Entry.HostKeyFingerprint != "SHA256:its-own" {
			t.Fatalf("a %s machine written over with the factory's key: %+v", phase, got)
		}
	}

	// Set up anew, it shows the factory's key when looked at by it: it is joined again.
	_ = c.Get(ctx, client.ObjectKeyFromObject(machine), stored)
	stored.Status.Entry.HostKeyFingerprint = factoryKey
	_ = c.Status().Update(ctx, stored)
	if got := status(machine); got.Phase != stationv1alpha1.MachineAdmitted || got.Entry.HostKeyFingerprint != factoryKey {
		t.Fatalf("a joined machine set up anew is joined again: %+v", got)
	}
}

// A joined machine says its class is at fault as long as it is: nobody looks at a joined machine anew.
func TestAJoinedMachineForgetsTheProblemOfItsRepairedClass(t *testing.T) {
	ctx := context.Background()
	machine := discoveredMachine(1, true)
	machine.Status.Phase, machine.Status.ClusterID, machine.Status.NodeName = stationv1alpha1.MachineJoined, "robots", "s1u-01-x86"
	machine.Status.Entry.HostKeyFingerprint = "SHA256:its-own"
	r, c, inspections := machineFixture(t, machine, &stationv1alpha1.NodeAdmission{Spec: stationv1alpha1.NodeAdmissionSpec{ClusterID: "robots"},
		ObjectMeta: metav1.ObjectMeta{Namespace: "agents-robots", Name: "s1u-01-x86", Annotations: map[string]string{stationv1alpha1.EntryHostKeyAnnotation: "SHA256:its-own"}}})
	class := &stationv1alpha1.NodeClass{}
	if err := c.Get(ctx, types.NamespacedName{Name: "s1u"}, class); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ model, problem string }{{"unregistered", stationv1alpha1.MachineUnknownModel}, {class.Spec.Model, ""}} {
		class.Spec.Model = step.model
		if err := c.Update(ctx, class); err != nil {
			t.Fatal(err)
		}
		if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
			t.Fatal(err)
		}
		stored := &stationv1alpha1.Machine{}
		if err := c.Get(ctx, client.ObjectKeyFromObject(machine), stored); err != nil {
			t.Fatal(err)
		}
		if got := stored.Status; got.Problem != step.problem || (got.Message == "") != (step.problem == "") || got.Phase != stationv1alpha1.MachineJoined || inspections.calls != 0 {
			t.Fatalf("want problem %q: %+v, %d inspections", step.problem, got, inspections.calls)
		}
	}
}

func TestAMachineIsLookedAtOnceItIsKnownWhereAndAgainAfterAFaultOfTheDial(t *testing.T) {
	ctx := context.Background()
	machine := discoveredMachine(1, false)
	address := machine.Status.Entry.Address
	// Station API has created the Machine and not yet said where it saw it.
	machine.Status.Entry = stationv1alpha1.MachineEntry{}
	reconciler, c, inspections := machineFixture(t, machine)
	if _, err := reconciler.Reconcile(ctx, machineRequest(machine)); err != nil || inspections.calls != 0 {
		t.Fatalf("a machine without an address was looked at: %d logins, %v", inspections.calls, err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(machine), machine); err != nil {
		t.Fatal(err)
	}
	seen := metav1.Now()
	machine.Status.Entry = stationv1alpha1.MachineEntry{Address: address, HostKeyFingerprint: factoryKey, LastSeen: &seen}
	if err := c.Status().Update(ctx, machine); err != nil {
		t.Fatal(err)
	}
	// The relay does not answer: nothing was learned of the machine, which says so, and the next pass logs in again.
	inspections.refused[address] = fmt.Errorf("%w: connect to its relay 10.254.240.5:7022: timeout", ErrSSHRelayUnreachable)
	if _, err := reconciler.Reconcile(ctx, machineRequest(machine)); err == nil {
		t.Fatal("a fault of the dial was not returned")
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(machine), machine); err != nil || machine.Status.InspectedAt != nil ||
		machine.Status.Problem != stationv1alpha1.MachineHubUnreachable || !strings.Contains(machine.Status.Message, "last saw the machine at "+seen.UTC().Format(time.RFC3339)) {
		t.Fatalf("a fault of the dial was taken for a look at the machine, or not said: %+v, %v", machine.Status, err)
	}
	// The same fault again, in other words: the Machine's status does not change, so it is not queued again past the backoff.
	said := machine.Status
	inspections.refused[address] = fmt.Errorf("%w: its relay 10.254.240.5:7022 answered \"\": read tcp 10.0.0.1:44897->10.254.240.5:7022: connection reset by peer", ErrSSHRelayUnreachable)
	if _, err := reconciler.Reconcile(ctx, machineRequest(machine)); err == nil {
		t.Fatal("a fault of the dial was not returned")
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(machine), machine); err != nil || !reflect.DeepEqual(machine.Status, said) {
		t.Fatalf("the same fault was written again: %+v, %v", machine.Status, err)
	}
	// Any other fault is said too.
	inspections.refused[address] = fmt.Errorf("remote command failed")
	if _, err := reconciler.Reconcile(ctx, machineRequest(machine)); err == nil {
		t.Fatal("a fault of the dial was not returned")
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(machine), machine); err != nil || machine.Status.InspectedAt != nil || machine.Status.Problem != stationv1alpha1.MachineInspectFailed {
		t.Fatalf("a fault of the dial was not said: %+v, %v", machine.Status, err)
	}
	delete(inspections.refused, address)
	inspections.seen[address] = MachineInspection{Serial: "1794925030610", NodeHostKey: "SHA256:node"}
	if _, err := reconciler.Reconcile(ctx, machineRequest(machine)); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(machine), machine); err != nil || machine.Status.Phase != stationv1alpha1.MachineDiscovered || machine.Status.Serial != "1794925030610" ||
		machine.Status.Problem != "" || machine.Status.Message != "" {
		t.Fatalf("the machine was not read after the fault: %+v, %v", machine.Status, err)
	}
}

// A joined machine set up anew is looked at again; the same fault of the dial in other words does not change its
// status, so it is not queued again past the backoff.
func TestAJoinedMachineSetUpAnewSaysAFaultOfTheDialOnce(t *testing.T) {
	ctx := context.Background()
	machine := discoveredMachine(1, false)
	machine.Status.Phase, machine.Status.ClusterID, machine.Status.NodeName = stationv1alpha1.MachineJoined, "robots", "s1u-01-x86"
	seen := metav1.Now()
	machine.Status.Entry.LastSeen = &seen
	address := machine.Status.Entry.Address
	reconciler, c, inspections := machineFixture(t, machine, &stationv1alpha1.NodeAdmission{
		ObjectMeta: metav1.ObjectMeta{Namespace: "agents-robots", Name: "s1u-01-x86", Annotations: map[string]string{stationv1alpha1.EntryHostKeyAnnotation: "SHA256:its-own"}}})
	var said stationv1alpha1.MachineStatus
	for pass, port := range []int{44897, 51234} {
		inspections.refused[address] = fmt.Errorf("%w: read tcp 10.0.0.1:%d->10.254.240.5:7022: connection reset by peer", ErrSSHRelayUnreachable, port)
		if _, err := reconciler.Reconcile(ctx, machineRequest(machine)); err == nil || inspections.calls != pass+1 {
			t.Fatalf("pass %d: a fault of the dial was not returned: %d logins, %v", pass, inspections.calls, err)
		}
		if err := c.Get(ctx, client.ObjectKeyFromObject(machine), machine); err != nil {
			t.Fatal(err)
		}
		if pass == 0 {
			said = machine.Status
		}
	}
	if said.Phase != stationv1alpha1.MachineJoined || said.Problem != stationv1alpha1.MachineHubUnreachable || !reflect.DeepEqual(machine.Status, said) {
		t.Fatalf("the fault was not said, or written again: first %+v, then %+v", said, machine.Status)
	}
}

// The hub no longer reaches an admitted machine: the Machine says so, with when a hub last saw it, and the machine
// is joined once it is reached again.
func TestAnAdmittedMachineTheHubCannotReachSaysSoAndJoinsOnceReached(t *testing.T) {
	ctx := context.Background()
	machine := discoveredMachine(1, true)
	lastSeen := metav1.NewTime(time.Date(2026, 11, 18, 3, 53, 0, 0, time.UTC))
	machine.Status.Entry.LastSeen = &lastSeen
	address := machine.Status.Entry.Address
	reconciler, c, inspections := machineFixture(t, machine)
	now := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	reconciler.Now = func() time.Time { return now }
	inspections.refused[address] = fmt.Errorf("%w: %s:22, through relay 10.254.240.5:7022", ErrSSHSiteHostUnreachable, address)
	if _, err := reconciler.Reconcile(ctx, machineRequest(machine)); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(machine), machine); err != nil || machine.Status.Problem != stationv1alpha1.MachineEntryUnreachable ||
		machine.Status.Phase != stationv1alpha1.MachineDiscovered || !strings.Contains(machine.Status.Message, "a hub last saw the machine at 2026-11-18T03:53:00Z") {
		t.Fatalf("an admitted machine the hub cannot reach: %+v, %v", machine.Status, err)
	}
	delete(inspections.refused, address)
	inspections.seen[address] = MachineInspection{Serial: "1794925030610", NodeHostKey: "SHA256:node"}
	now = now.Add(machineInspectEvery)
	if _, err := reconciler.Reconcile(ctx, machineRequest(machine)); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(machine), machine); err != nil || machine.Status.Problem != "" || machine.Status.Message != "" ||
		machine.Status.Phase != stationv1alpha1.MachineAdmitted || machine.Status.Operation == "" {
		t.Fatalf("the machine reached again was not joined: %+v, %v", machine.Status, err)
	}
}

func TestAMachineWhoseClassLacksAPasswordIsNotLoggedInToUntilItIsEntered(t *testing.T) {
	ctx := context.Background()
	machine := discoveredMachine(1, false)
	// Where nothing listens: a login that is tried is refused at once.
	machine.Status.Entry.Address = "127.0.0.1"
	reconciler, c, _ := machineFixture(t, machine, rlarkSecret("s1u-access", map[string]string{"password": "entry-secret"}))
	class := &stationv1alpha1.NodeClass{}
	if err := c.Get(ctx, types.NamespacedName{Name: "s1u"}, class); err != nil {
		t.Fatal(err)
	}
	class.Spec.Access.Entry.Port = 1
	if err := c.Update(ctx, class); err != nil {
		t.Fatal(err)
	}
	reconciler.Inspector = SSHMachineInspector{Access: NodeClassAccess{Reader: c, Namespace: "default"}}
	status := func() stationv1alpha1.MachineStatus {
		if _, err := reconciler.Reconcile(ctx, machineRequest(machine)); err != nil {
			t.Fatal(err)
		}
		read := &stationv1alpha1.Machine{}
		if err := c.Get(ctx, client.ObjectKeyFromObject(machine), read); err != nil {
			t.Fatal(err)
		}
		return read.Status
	}
	if got := status(); got.Problem != stationv1alpha1.MachineAccessUnconfigured || strings.Contains(got.Message, "entry-secret") {
		t.Fatalf("a machine whose class has no x86 password: %+v", got)
	}
	// Entered: the next sighting logs in, and finds nobody at the address.
	if err := c.Update(ctx, rlarkSecret("s1u-access", map[string]string{"password": "entry-secret", "x86_password": "node-secret"})); err != nil {
		t.Fatal(err)
	}
	if _, err := reconciler.Reconcile(ctx, machineRequest(machine)); err == nil || !strings.Contains(err.Error(), "connect SSH") {
		t.Fatalf("the machine was not looked at once the password was entered: %v", err)
	}
}

func TestAJoinedRoutedRobotSeenAtANewAddressKeepsItsMachineAndHolder(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 2, 3, 0, 0, 0, time.UTC)
	seen1 := metav1.NewTime(now.Add(-time.Minute))
	seen2 := metav1.NewTime(now)

	joined := discoveredMachine(1, true)
	joined.Name = "lab-ipc0a83d1e"
	joined.Spec.Admit.Holder = stationv1alpha1.RobotHeldVendor
	joined.Status.Phase = stationv1alpha1.MachineJoined
	joined.Status.ClusterID = "robots"
	joined.Status.NodeName = "s1u-350"
	joined.Status.Serial = "1794925030610"
	joined.Status.NodeHostKeyFingerprint = "SHA256:x86-350"
	joined.Status.Entry = stationv1alpha1.MachineEntry{
		Address: "192.168.61.30", Port: 22, HostKeyFingerprint: factoryKey,
		Via: "10.254.240.1:18022", LastSeen: &seen1, DiscoveryScanID: "scan-1",
	}

	moved := discoveredMachine(2, false)
	moved.Name = "lab-ipc0a83d2d"
	moved.Status.Entry = stationv1alpha1.MachineEntry{
		Address: "192.168.61.45", Port: 22, HostKeyFingerprint: factoryKey,
		Via: "10.254.240.1:18022", LastSeen: &seen2, DiscoveryScanID: "scan-2",
	}

	reconciler, c, inspections := machineFixture(t, joined, moved)
	reconciler.Now = func() time.Time { return now }
	inspections.seen["192.168.61.45"] = MachineInspection{Serial: "1794925030610", NodeHostKey: "SHA256:x86-350", BodySerial: "S1U-350"}

	if _, err := reconciler.Reconcile(ctx, machineRequest(moved)); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(joined), joined); err != nil {
		t.Fatalf("joined Machine missing: %v", err)
	}
	if joined.Status.Phase != stationv1alpha1.MachineJoined || joined.Status.NodeName != "s1u-350" ||
		joined.Spec.Admit.Holder != stationv1alpha1.RobotHeldVendor || joined.Status.Entry.Address != "192.168.61.45" ||
		joined.Status.Entry.DiscoveryScanID != "scan-2" {
		t.Fatalf("joined Machine did not keep identity at new address: spec=%+v status=%+v", joined.Spec, joined.Status)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(moved), moved); !apierrors.IsNotFound(err) {
		t.Fatalf("duplicate sighting was not removed: %v", err)
	}
}

// A robot joined before robots could change hands (its join has no holder) is RLark's as its NodeAdmission says:
// asked to be its vendor's, it is returned.
func TestARobotJoinedBeforeItCouldChangeHandsIsReturned(t *testing.T) {
	ctx := context.Background()
	machine := discoveredMachine(1, true)
	r, c, inspections := machineFixture(t, machine)
	inspections.seen[machine.Status.Entry.Address] = MachineInspection{Serial: "1794925030600", NodeHostKey: "SHA256:node"}
	stored, operation := &stationv1alpha1.Machine{}, &stationv1alpha1.NodeOperation{}
	step := func() {
		t.Helper()
		if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
			t.Fatal(err)
		}
		if err := c.Get(ctx, client.ObjectKeyFromObject(machine), stored); err != nil {
			t.Fatal(err)
		}
		operation = &stationv1alpha1.NodeOperation{}
		if err := c.Get(ctx, types.NamespacedName{Namespace: "agents-robots", Name: stored.Status.Operation}, operation); err != nil {
			t.Fatal(err)
		}
	}
	step()
	operation.Status.Phase = "Succeeded"
	if err := c.Status().Update(ctx, operation); err != nil {
		t.Fatal(err)
	}
	step()
	if stored.Status.Phase != stationv1alpha1.MachineJoined || operation.Spec.Holder != "" {
		t.Fatalf("joined without a holder: %+v %+v", stored.Status, operation.Spec)
	}
	if err := setRobotHolder(ctx, r.Reader, r.Client, types.NamespacedName{Namespace: "agents-robots", Name: "s1u-01-x86"}, stationv1alpha1.RobotHeldRLark); err != nil {
		t.Fatal(err)
	}
	stored.Spec.Admit.Holder = stationv1alpha1.RobotHeldVendor
	stored.Generation++
	if err := c.Update(ctx, stored); err != nil {
		t.Fatal(err)
	}
	step()
	if operation.Spec.Action != "Return" || operation.Spec.Holder != stationv1alpha1.RobotHeldVendor {
		t.Fatalf("the return: %+v", operation.Spec)
	}
}

// A robot that does not answer is returned without it: it leaves its cluster
// and is its vendor's at once, its handover owed; once it answers, that handover is a return of its own.
func TestARobotThatDoesNotAnswerIsReturnedAndItsHandoverDoneWhenItAnswers(t *testing.T) {
	ctx := context.Background()
	machine := discoveredMachine(1, true)
	r, c, inspections := machineFixture(t, machine)
	inspections.seen[machine.Status.Entry.Address] = MachineInspection{Serial: "1794925030600", NodeHostKey: "SHA256:node"}
	stored, operation := &stationv1alpha1.Machine{}, &stationv1alpha1.NodeOperation{}
	admission := types.NamespacedName{Namespace: "agents-robots", Name: "s1u-01-x86"}
	step := func(done bool) {
		t.Helper()
		if done {
			operation.Status.Phase = "Succeeded"
			if err := c.Status().Update(ctx, operation); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
			t.Fatal(err)
		}
		if err := c.Get(ctx, client.ObjectKeyFromObject(machine), stored); err != nil {
			t.Fatal(err)
		}
		operation = &stationv1alpha1.NodeOperation{}
		if err := c.Get(ctx, types.NamespacedName{Namespace: "agents-robots", Name: stored.Status.Operation}, operation); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(change func(*stationv1alpha1.MachineAdmit)) {
		t.Helper()
		change(stored.Spec.Admit)
		stored.Generation++
		if err := c.Update(ctx, stored); err != nil {
			t.Fatal(err)
		}
	}
	step(false)
	step(true)
	if err := setRobotHolder(ctx, r.Reader, r.Client, admission, stationv1alpha1.RobotHeldRLark); err != nil {
		t.Fatal(err)
	}
	ask(func(admit *stationv1alpha1.MachineAdmit) {
		admit.Holder, admit.Offline = stationv1alpha1.RobotHeldVendor, true
	})
	step(false)
	if stages := stageNames(kindOf(operation)); operation.Spec.Action != "Return" || !slices.Equal(stages, []string{"Preflight", "Drain", "DeleteNode", "Hold"}) {
		t.Fatalf("the return without the robot: %+v %v", operation.Spec, stages)
	}
	// Its Hold: the vendor's, the handover owed.
	if err := updateRobotAdmission(ctx, r.Reader, r.Client, admission, vendorKeepsComponents); err != nil {
		t.Fatal(err)
	}
	if err := updateRobotAdmission(ctx, r.Reader, r.Client, admission, func(admission *stationv1alpha1.NodeAdmission) { oweHandover(admission, true, time.Now()) }); err != nil {
		t.Fatal(err)
	}
	step(true)
	returned := operation.Name
	if stored.Status.Phase != stationv1alpha1.MachineJoined || returned == "" {
		t.Fatalf("returned without the robot: %+v", stored.Status)
	}
	step(false)
	if operation.Name != returned {
		t.Fatalf("an offline Machine started %s while the robot does not answer", operation.Name)
	}
	// It answers: HeldRobotReconciler takes the offline back, and the handover is a return with the robot.
	ask(func(admit *stationv1alpha1.MachineAdmit) { admit.Offline = false })
	step(false)
	if stages := stageNames(kindOf(operation)); operation.Name == returned || operation.Spec.Action != "Return" || stages[1] != "Park" {
		t.Fatalf("the owed handover: %s %+v %v", operation.Name, operation.Spec, stages)
	}
}

// A robot whose Machine was made anew meets an earlier operation under the name of its return, or its last operation is
// gone, or its Machine names none; in each case it changes hands, with no record touched by hand.
func TestARobotIsReturnedWhateverIsLeftOfItsOperations(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, c client.Client, stored *stationv1alpha1.Machine, joined *stationv1alpha1.NodeOperation)
	}{
		{"its name taken by an earlier Machine's operation", func(t *testing.T, c client.Client, stored *stationv1alpha1.Machine, _ *stationv1alpha1.NodeOperation) {
			earlier := &stationv1alpha1.NodeOperation{
				ObjectMeta: metav1.ObjectMeta{Namespace: "agents-robots", Name: fmt.Sprintf("join-s1u-01-x86-%d", stored.Generation+1)},
				Spec:       stationv1alpha1.NodeOperationSpec{RequestID: "lab-earlier-2", Action: "Return", NodeName: "s1u-01-x86", Holder: stationv1alpha1.RobotHeldVendor},
			}
			if err := c.Create(context.Background(), earlier); err != nil {
				t.Fatal(err)
			}
			earlier.Status.Phase = "Succeeded"
			if err := c.Status().Update(context.Background(), earlier); err != nil {
				t.Fatal(err)
			}
		}},
		{"its last operation gone", func(t *testing.T, c client.Client, _ *stationv1alpha1.Machine, joined *stationv1alpha1.NodeOperation) {
			if err := c.Delete(context.Background(), joined); err != nil {
				t.Fatal(err)
			}
		}},
		{"no operation named, as after a withdrawn change of hands", func(t *testing.T, c client.Client, stored *stationv1alpha1.Machine, _ *stationv1alpha1.NodeOperation) {
			// Its entry device shows a key of its own: with the factory's the machine is looked at anew, which hides this.
			stored.Status.Operation, stored.Status.Entry.HostKeyFingerprint = "", "SHA256:own"
			if err := c.Status().Update(context.Background(), stored); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			machine := discoveredMachine(1, true)
			machine.UID, machine.CreationTimestamp = "machine-uid", metav1.Time{} // the fake API gives its operations no time either
			r, c, inspections := machineFixture(t, machine)
			inspections.seen[machine.Status.Entry.Address] = MachineInspection{Serial: "1794925030600", NodeHostKey: "SHA256:node"}
			stored := &stationv1alpha1.Machine{}
			reconcile := func() *stationv1alpha1.NodeOperation {
				t.Helper()
				if _, err := r.Reconcile(ctx, machineRequest(machine)); err != nil {
					t.Fatal(err)
				}
				if err := c.Get(ctx, client.ObjectKeyFromObject(machine), stored); err != nil {
					t.Fatal(err)
				}
				operation := &stationv1alpha1.NodeOperation{}
				if err := c.Get(ctx, types.NamespacedName{Namespace: "agents-robots", Name: stored.Status.Operation}, operation); err != nil && !apierrors.IsNotFound(err) {
					t.Fatal(err)
				}
				return operation
			}
			joined := reconcile()
			joined.Status.Phase = "Succeeded"
			if err := c.Status().Update(ctx, joined); err != nil {
				t.Fatal(err)
			}
			reconcile()
			if err := setRobotHolder(ctx, r.Reader, r.Client, types.NamespacedName{Namespace: "agents-robots", Name: "s1u-01-x86"}, stationv1alpha1.RobotHeldRLark); err != nil {
				t.Fatal(err)
			}
			tc.setup(t, c, stored, joined)
			stored.Spec.Admit.Holder = stationv1alpha1.RobotHeldVendor
			stored.Generation++
			if err := c.Update(ctx, stored); err != nil {
				t.Fatal(err)
			}
			returned := reconcile()
			if returned.Spec.Action != "Return" || returned.Spec.Holder != stationv1alpha1.RobotHeldVendor || returned.Status.Phase != "" {
				t.Fatalf("no return of its own began: %s %+v %+v", stored.Status.Operation, returned.Spec, returned.Status)
			}
			// A pass whose status write was lost comes again: it finds the return it began.
			if err := c.Get(ctx, client.ObjectKeyFromObject(machine), stored); err != nil {
				t.Fatal(err)
			}
			stored.Status.Phase, stored.Status.Operation = stationv1alpha1.MachineJoined, joined.Name
			if err := c.Status().Update(ctx, stored); err != nil {
				t.Fatal(err)
			}
			now := r.Now()
			r.Now = func() time.Time { return now.Add(2 * time.Second) }
			if again := reconcile(); again.Name != returned.Name {
				t.Fatalf("a second return began: %s beside %s", again.Name, returned.Name)
			}
		})
	}
}

// vendorKeepsComponents is what the end of a return (Hold) writes on a robot's admission.
func vendorKeepsComponents(admission *stationv1alpha1.NodeAdmission) {
	holdRobot(admission, stationv1alpha1.RobotHeldVendor, true)
}

func TestAnOperationIsFollowedOnlyWhenItIsOfThisMachine(t *testing.T) {
	for _, tc := range []struct {
		name string
		age  time.Duration // of the operation that has the name, against the Machine's creation
		want string
	}{
		{"made for the Machine by a pass before", time.Minute, "join-n-1"},
		{"made for an earlier Machine of the name", -time.Minute, "join-n-1-machine-uid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			machine := discoveredMachine(1, true)
			machine.UID = "machine-uid"
			r, c, _ := machineFixture(t, machine)
			operation := &stationv1alpha1.NodeOperation{
				ObjectMeta: metav1.ObjectMeta{Namespace: "agents-robots", Name: "join-n-1"},
				Spec:       stationv1alpha1.NodeOperationSpec{RequestID: machine.Name + "-1", Action: "Join", NodeName: "n"},
			}
			existing := operation.DeepCopy()
			existing.CreationTimestamp = metav1.NewTime(machine.CreationTimestamp.Add(tc.age))
			if err := c.Create(context.Background(), existing); err != nil {
				t.Fatal(err)
			}
			spent, err := machinePass{MachineReconciler: r, machine: machine}.createOperation(context.Background(), operation, false)
			if spent || err != nil || operation.Name != tc.want {
				t.Fatalf("spent %v, operation %s, want %s: %v", spent, operation.Name, tc.want, err)
			}
		})
	}
}
