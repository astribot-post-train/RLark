package workflow

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	ktesting "k8s.io/client-go/testing"
)

// codeGateway is a Gateway whose machines join by a code: a fake station-controller answers every admission with the
// tunnel of its code, and the machines' APIs are reached.
func codeGateway(t *testing.T) *Service {
	t.Helper()
	network := provisionTestNetwork()
	network.SetUID("network-uid")
	g := provisionGateway(t, network)
	g.stationBootstrap = &fakeStationBootstrap{}
	g.kubeClient.(*clientset.Clientset).PrependReactor("create", "clusterprovisions", func(action ktesting.Action) (bool, runtime.Object, error) {
		action.(ktesting.CreateAction).GetObject().(*rlarkv1alpha1.ClusterProvision).UID = "provision"
		return false, nil, nil
	})
	wait, reach := codeWait, reachAPI
	codeWait, reachAPI = 5*time.Millisecond, func(context.Context, string) error { return nil }
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ; ctx.Err() == nil; time.Sleep(5 * time.Millisecond) {
			list, _ := g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace("rlark-shenzhen-gpu").List(ctx, metav1.ListOptions{})
			for i := range list.Items {
				item := &list.Items[i]
				if config, _, _ := unstructured.NestedString(item.Object, "status", "joinConfig"); config == "" {
					_ = unstructured.SetNestedField(item.Object, `{"address":"10.254.240.9/32","mtu":1380,"peers":[{"publicKey":"HUB","endpoint":"203.0.113.7:51820","allowedIPs":["10.254.240.2/32","10.254.240.0/24"],"keepaliveSeconds":25},{"publicKey":"LAN","endpoint":"192.168.60.173:51820","allowedIPs":["10.254.240.3/32"]}]}`, "status", "joinConfig")
					_, _ = g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace("rlark-shenzhen-gpu").Update(ctx, item, metav1.UpdateOptions{})
				}
			}
		}
	}()
	t.Cleanup(func() { stop(); <-done; codeWait, reachAPI = wait, reach })
	return g
}

const createByCode = `{"site":"shenzhen","type":"gpu","node_name":"desk"}`

func provisionAt(t *testing.T, g *Service, stage string) *rlarkv1alpha1.ClusterProvision {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		p, err := g.kubeClient.RlinfV1alpha1().ClusterProvisions().Get(context.Background(), "rlark-shenzhen-gpu", metav1.GetOptions{})
		if err == nil && p.Status.Stage == stage {
			return p
		}
	}
	p, err := g.kubeClient.RlinfV1alpha1().ClusterProvisions().Get(context.Background(), "rlark-shenzhen-gpu", metav1.GetOptions{})
	t.Fatalf("the making did not reach %s: %+v %v", stage, p.Status.Stages, err)
	return nil
}

// A machine with no address of its own becomes a cluster's control plane by a code: its site is declared with no hub,
// the code's line opens a tunnel to a public hub, and what the machine hands over carries the making on.
func TestAMachineBecomesAControlPlaneByACode(t *testing.T) {
	g := codeGateway(t)
	var admin []byte
	withProvisionStages(t, map[string]func(*provisionRun, context.Context, *rlarkv1alpha1.ClusterProvision) (string, error){
		stageDeclare: (*provisionRun).declare, stageControlPlane: (*provisionRun).controlPlane,
		stageAgent: func(r *provisionRun, ctx context.Context, p *rlarkv1alpha1.ClusterProvision) (string, error) {
			var err error
			admin, err = r.adminConf(ctx, p)
			return "", err
		},
		stageStation: func(r *provisionRun, ctx context.Context, p *rlarkv1alpha1.ClusterProvision) (string, error) {
			return "", r.g.forgetControlPlane(ctx, p.Name)
		},
		stageAddons: func(*provisionRun, context.Context, *rlarkv1alpha1.ClusterProvision) (string, error) { return "", nil },
		stageAccept: func(*provisionRun, context.Context, *rlarkv1alpha1.ClusterProvision) (string, error) { return "", nil },
	})
	if status, body := provisionCall(t, g, "POST", "/cluster-provisions", "", `{"site":"shenzhen","type":"gpu","node_name":"desk","address":"1.2.3.4","user":"root","password":"x"}`); status != 400 {
		t.Fatalf("a machine both by code and by SSH: %d %v", status, body)
	}
	if status, body := provisionCall(t, g, "POST", "/cluster-provisions", "", createByCode); status != 201 {
		t.Fatalf("create: %d %v", status, body)
	}
	p := provisionAt(t, g, stageControlPlane)
	network, _ := g.siteNetwork(context.Background())
	if provisioning.SiteOf(network, p.Name) != "shenzhen" || provisioning.NameAddress(network.Spec.Names, "cp.rlark-shenzhen-gpu.rlark.internal") != p.Status.Facts.TunnelAddress {
		t.Fatalf("declared: %v", network.Spec)
	}
	for _, node := range network.Spec.Nodes {
		if node.ClusterID == p.Name {
			t.Fatalf("the machine is no hub: %+v", node)
		}
	}

	status, issued := provisionCall(t, g, "POST", "/cluster-provisions/rlark-shenzhen-gpu/code", "", `{"ttl_seconds":86400}`)
	if status != 201 {
		t.Fatalf("code: %d %v", status, issued)
	}
	encoded := strings.TrimSuffix(strings.TrimPrefix(issued["command"].(string), "echo "), " | base64 -d | sudo sh")
	script, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Endpoint = 203.0.113.7:51820", "ip address add 10.254.240.9/32", "mtu 1380", "https://10.254.240.1:18443/b/" + issued["code"].(string)} {
		if !strings.Contains(string(script), want) {
			t.Errorf("the line does not hold %q:\n%s", want, script)
		}
	}
	if strings.Contains(string(script), "LAN") {
		t.Errorf("a hub with a private endpoint is not dialled from the Internet:\n%s", script)
	}
	admission, _ := g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(p.Name).Get(context.Background(), "desk", metav1.GetOptions{})
	spec := admission.Object["spec"].(map[string]interface{})
	if spec["address"] != p.Status.Facts.TunnelAddress || spec["controlPlane"].(map[string]interface{})["podSubnet"] != p.Status.Facts.PodSubnet || len(spec["joinKey"].(string)) != 44 {
		t.Fatalf("admission: %v", spec)
	}
	if strings.Contains(string(script), spec["joinKey"].(string)) {
		t.Error("the line holds the private key, not the public one that is stored")
	}

	if _, err := g.rawClient.CoreV1().Secrets(stationidentity.ControlPlaneNamespace).Create(context.Background(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: stationidentity.ControlPlaneSecretName(p.Name), Namespace: stationidentity.ControlPlaneNamespace},
		Data: map[string][]byte{stationidentity.ControlPlaneKubeconfig: []byte("the kubeconfig"), stationidentity.ControlPlaneRegistryCA: []byte("the CA"),
			stationidentity.ControlPlaneGPUs: []byte("NVIDIA RTX 3090\nNVIDIA RTX 3090\n")},
	}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	p = waitProvision(t, g, p.Name)
	if p.Status.Phase != rlarkv1alpha1.ClusterProvisionSucceeded || string(admin) != "the kubeconfig" || p.Status.Facts.RegistryCA != "the CA" ||
		len(p.Status.Facts.GPUs) != 1 || p.Status.Facts.GPUs[0].Count != 2 {
		t.Fatalf("made: %+v, admin %q", p.Status, admin)
	}
	if _, err := g.handedOver(context.Background(), p); err == nil {
		t.Error("what the machine handed over is still there")
	}
}

// A machine that redeemed its code long ago and handed nothing over stops the making, which can then be cleared.
func TestAMachineThatNeverBecomesTheControlPlaneStopsTheMaking(t *testing.T) {
	g := codeGateway(t)
	withProvisionStages(t, map[string]func(*provisionRun, context.Context, *rlarkv1alpha1.ClusterProvision) (string, error){
		stageDeclare: (*provisionRun).declare, stageControlPlane: (*provisionRun).controlPlane,
	})
	if status, body := provisionCall(t, g, "POST", "/cluster-provisions", "", createByCode); status != 201 {
		t.Fatalf("create: %d %v", status, body)
	}
	provisionAt(t, g, stageControlPlane)
	admission := &unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeAdmission",
		"metadata": map[string]interface{}{"name": "desk", "namespace": "rlark-shenzhen-gpu"},
		"spec":     map[string]interface{}{"publicKey": "KEY", "redeemedAt": time.Now().Add(-codeMachineWithin - time.Minute).UTC().Format(time.RFC3339)}}}
	if _, err := g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace("rlark-shenzhen-gpu").Create(context.Background(), admission, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	p := waitProvision(t, g, "rlark-shenzhen-gpu")
	if stage := p.Status.Stages[3]; p.Status.Phase != rlarkv1alpha1.ClusterProvisionFailed || !strings.Contains(stage.Message, "redeemed the code") {
		t.Fatalf("status = %+v", p.Status)
	}
}

// A code that expires stops the making, which is retried without a password; one that waits goes on over a restart of
// the Gateway, and clearing withdraws its code.
func TestACodeThatExpiresStopsTheMakingAndARestartGoesOnWaiting(t *testing.T) {
	g := codeGateway(t)
	withProvisionStages(t, map[string]func(*provisionRun, context.Context, *rlarkv1alpha1.ClusterProvision) (string, error){
		stageDeclare: (*provisionRun).declare, stageControlPlane: (*provisionRun).controlPlane,
	})
	if status, body := provisionCall(t, g, "POST", "/cluster-provisions", "", createByCode); status != 201 {
		t.Fatalf("create: %d %v", status, body)
	}
	provisionAt(t, g, stageControlPlane)
	if status, body := provisionCall(t, g, "POST", "/cluster-provisions/rlark-shenzhen-gpu/code", "", ``); status != 201 {
		t.Fatalf("code: %d %v", status, body)
	}
	admissions := g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace("rlark-shenzhen-gpu")
	expire := func() {
		admission, _ := admissions.Get(context.Background(), "desk", metav1.GetOptions{})
		_ = unstructured.SetNestedField(admission.Object, "2020-01-01T00:00:00Z", "spec", "expiresAt")
		if _, err := admissions.Update(context.Background(), admission, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	expire()
	if p := waitProvision(t, g, "rlark-shenzhen-gpu"); p.Status.Phase != rlarkv1alpha1.ClusterProvisionFailed || p.Status.Stage != stageControlPlane {
		t.Fatalf("expired: %+v", p.Status)
	}
	if status, body := provisionCall(t, g, "POST", "/cluster-provisions/rlark-shenzhen-gpu/code", "", ``); status != 200 {
		t.Fatalf("another code: %d %v", status, body)
	}
	if status, body := provisionCall(t, g, "POST", "/cluster-provisions/rlark-shenzhen-gpu/retry", "", `{}`); status != 202 {
		t.Fatalf("retry without a password: %d %v", status, body)
	}
	provisionAt(t, g, stageControlPlane)

	// Another Gateway starts while the making waits.
	restarted := &Service{kubeClient: g.kubeClient, rawClient: g.rawClient, stationClient: g.stationClient, hooks: g.hooks, http: g.http, stationBootstrap: g.stationBootstrap, namespace: g.namespace}
	if err := g.writeProvisionStatus(context.Background(), "rlark-shenzhen-gpu", func(s *rlarkv1alpha1.ClusterProvisionStatus) { s.Phase = rlarkv1alpha1.ClusterProvisionRunning }); err != nil {
		t.Fatal(err)
	}
	if err := restarted.InterruptProvisions(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !restarted.provisions.running["rlark-shenzhen-gpu"] {
		t.Fatal("the restarted Gateway does not wait for the machine")
	}
	expire()
	waitProvision(t, restarted, "rlark-shenzhen-gpu")
	waitProvision(t, g, "rlark-shenzhen-gpu")
}
