package controller

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// An entry device that answers only after the robot was reached through its tunnel, and after the stage that logged in
// ended, is sent no password: the one the stage held is gone by then.
func TestALoginThatComesTooLateSendsNoPassword(t *testing.T) {
	ctx := context.Background()
	robot := newInstallRobot(t)
	robot.node.run = func(command string, _ []byte) (string, uint32) {
		if command == "ip -4 route show default" {
			return "default via 192.168.0.11 dev enp2s0\n", 0
		}
		return "", 0
	}
	slow, err := net.Listen("tcp", net.JoinHostPort("127.0.0.5", strconv.Itoa(int(robot.entry.port()))))
	if err != nil {
		t.Fatal(err)
	}
	defer slow.Close()
	answer, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		conn, err := slow.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		<-answer
		device, err := net.Dial("tcp", robot.entry.address())
		if err != nil {
			return
		}
		go func() { _, _ = io.Copy(conn, device); _ = conn.Close() }()
		_, _ = io.Copy(device, conn)
		_ = device.Close()
	}()

	addons := t.TempDir()
	handover := filepath.Join(addons, "s1u-robot", handoverDirectory)
	if err := os.MkdirAll(handover, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(handover, "settle.sh"), []byte("true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	class := &stationv1alpha1.NodeClass{ObjectMeta: metav1.ObjectMeta{Name: "s1u"}, Spec: stationv1alpha1.NodeClassSpec{
		Uplink: &stationv1alpha1.NodeClassUplink{Setup: stationv1alpha1.NodeClassUplinkSetup{Addon: "s1u-robot"}},
		Access: &stationv1alpha1.NodeClassAccess{
			Entry: stationv1alpha1.NodeClassEntry{Port: robot.entry.port(), User: "orin", Password: stationv1alpha1.SecretValue{Secret: "s1u-access", Key: "password"}},
			Node:  stationv1alpha1.NodeClassHost{Address: "192.168.0.10", Port: robot.node.port(), User: "robot", Password: stationv1alpha1.SecretValue{Secret: "s1u-access", Key: "x86_password"}},
		}}}
	admission := &stationv1alpha1.NodeAdmission{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "s1u-314"},
		Status: stationv1alpha1.NodeAdmissionStatus{Address: "127.0.0.1"}}
	op := &stationv1alpha1.NodeOperation{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "join-1"}, Spec: stationv1alpha1.NodeOperationSpec{
		Action: "Join", NodeClass: "s1u", Admission: "s1u-314", NodeName: "s1u-314",
		SSH: &stationv1alpha1.NodeSSHConnection{NodeSSHEndpoint: stationv1alpha1.NodeSSHEndpoint{HostKeyFingerprint: robot.node.fingerprint()},
			Jump: &stationv1alpha1.NodeSSHHop{NodeSSHEndpoint: stationv1alpha1.NodeSSHEndpoint{Address: "127.0.0.5", HostKeyFingerprint: robot.entry.fingerprint()}}}}}
	scheme := runtime.NewScheme()
	_ = clientscheme.AddToScheme(scheme)
	_ = stationv1alpha1.AddToScheme(scheme)
	management := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(class, admission, rlarkSecret("s1u-access", map[string]string{"password": "entry-secret", "x86_password": "node-secret"})).Build()
	executor := &NodeLifecycleExecutor{Reader: management, Access: NodeClassAccess{Reader: management, Namespace: "default"}, Installer: &Installer{AddonsDirs: []string{addons}}, Now: time.Now}

	if done, _, err := stageSettle.run(executor, ctx, op); !done || err != nil {
		t.Fatalf("settle through the tunnel: %v %v", done, err)
	}
	close(answer)
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the late login is still open")
	}
	if sent := robot.entry.auths.Load(); sent != 0 {
		t.Fatalf("the entry device was sent %d passwords after the stage ended", sent)
	}
}
