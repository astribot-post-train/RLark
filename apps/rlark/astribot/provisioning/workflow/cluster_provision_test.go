package workflow

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	"github.com/gin-gonic/gin"
	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning/ownership"
	"github.com/rlinf/rlark/apps/rlark/astribot/release"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationmember"
	"github.com/rlinf/rlark/astribot/station/memberclient"
	"github.com/rlinf/rlark/astribot/station/sshlogin"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

// fakeMachine answers each script by the first line of it that a test names.
type fakeMachine struct {
	answers map[string]string
	ran     []string
	stdin   []string
	// keys are the scripts that changed root's authorized_keys.
	keys   []string
	closed bool
}

func (m *fakeMachine) Run(_ context.Context, script string, stdin io.Reader, line func(string)) (string, error) {
	if strings.Contains(script, "/root/.ssh/authorized_keys") {
		m.keys = append(m.keys, script)
		return "", nil
	}
	m.ran = append(m.ran, script)
	if stdin != nil {
		data, _ := io.ReadAll(stdin)
		m.stdin = append(m.stdin, string(data))
	}
	for marker, answer := range m.answers {
		if strings.Contains(script, marker) {
			if line != nil {
				for _, l := range strings.Split(answer, "\n") {
					line(l)
				}
			}
			return answer, nil
		}
	}
	return "", errors.New("no answer")
}

func (m *fakeMachine) Close() error { m.closed = true; return nil }

func provisionTestNetwork(declared ...map[string]interface{}) *unstructured.Unstructured {
	status := []interface{}{}
	for _, d := range declared {
		status = append(status, d)
	}
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "station.rlark.io/v1alpha1", "kind": "SiteNetwork",
		"metadata": map[string]interface{}{"name": "default", "namespace": "station-system"},
		"spec": map[string]interface{}{
			"pool":  "10.254.240.0/24",
			"sites": []interface{}{map[string]interface{}{"name": "office", "clusters": []interface{}{"rlark-local-dev-gpu"}, "mesh": true}},
			"names": []interface{}{
				map[string]interface{}{"name": "rlark-server", "address": "10.254.240.1"},
				map[string]interface{}{"name": provisioning.OriginName, "address": "10.0.2.57"},
				map[string]interface{}{"name": "cp.rlark-robot-s1u-01.rlark.internal", "address": "10.254.240.2"},
			},
			"nodes": []interface{}{map[string]interface{}{"clusterID": "rlark-ksyun-gpu", "nodeName": "10-0-2-57", "role": "Hub", "address": "10.254.240.3",
				"advertise": []interface{}{map[string]interface{}{"cidr": "10.0.2.0/24"}}}},
		},
		"status": map[string]interface{}{
			"declared": status,
		},
	}}
}

func provisionTestRecord() *corev1.ConfigMap {
	images, _ := json.Marshal(map[string]string{
		"cluster-agent": "registry.rlark.internal:5443/rlark/agent@sha256:aaaa", "tools": "registry.rlark.internal:5443/rlark/agent@sha256:bbbb",
		"node-agent": "registry.rlark.internal:5443/rlark/agent@sha256:aaaa", "station-agent": "registry.rlark.internal:5443/rlark/station-agent@sha256:cccc",
		"station-wireguard": "registry.rlark.internal:5443/rlark/station-wireguard@sha256:dddd", "cluster-check": "ubuntu",
	})
	addons, _ := json.Marshal(map[string]release.AddonState{"registry-trust": {Version: "v0.2.4"}})
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: release.RecordName, Namespace: release.RecordNamespace},
		Data: map[string]string{
			"release": "live-test", "registry": "registry.rlark.internal:5443", "images.json": string(images), "addons.json": string(addons),
			releaseFileMemberRBAC: "kind: Namespace", releaseFileOperationRBAC: "kind: ServiceAccount", releaseFileStationAgent: "kind: DaemonSet", releaseFileReleaseMemberRBAC: "kind: ServiceAccount",
		},
	}
}

func provisionGateway(t *testing.T, network *unstructured.Unstructured, objects ...runtime.Object) *Service {
	t.Helper()
	g := &Service{
		kubeClient: clientset.NewSimpleClientset(objects...),
		rawClient:  kubefake.NewSimpleClientset(provisionTestRecord()),
		stationClient: dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{stationidentity.SiteNetworkGVR: "SiteNetworkList", stationidentity.NodeAdmissionGVR: "NodeAdmissionList", stationidentity.NetworkEnrollmentGVR: "NetworkEnrollmentList"}, network,
			// A robot that joined by a code holds its tunnel address on its admission, not in the SiteNetwork.
			&unstructured.Unstructured{Object: map[string]interface{}{"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeAdmission",
				"metadata": map[string]interface{}{"name": "s1u-01-x86", "namespace": "rlark-local-dev-gpu"}, "status": map[string]interface{}{"address": "10.254.240.4"}}}),
	}
	// The Gateway's own namespace is not the record's (live runs it in default).
	g.namespace = "default"
	g.serverAddress = "https://rlark-server:8443"
	g.http = testHTTP()
	g.waitStep, g.now = time.Millisecond, time.Now
	return g
}

func TestChooseSubnetsTakesTheFirstPairFreeOfEveryNetwork(t *testing.T) {
	taken := []netip.Prefix{netip.MustParsePrefix("10.200.0.0/16"), netip.MustParsePrefix("10.203.4.0/24"), netip.MustParsePrefix("10.0.0.0/8")}
	if _, _, err := provisioning.ChooseSubnets(taken); err == nil {
		t.Fatal("10.0.0.0/8 covers every candidate; want an error")
	}
	pod, service, err := provisioning.ChooseSubnets(taken[:2])
	if err != nil || pod != "10.204.0.0/16" || service != "10.205.0.0/16" {
		t.Fatalf("subnets = %s %s %v, want 10.204.0.0/16 10.205.0.0/16 (10.200 and 10.203 are taken)", pod, service, err)
	}
}

// A network that cannot be read could be overlapped: no subnets are chosen beside it. A making that has none yet holds none.
func TestSubnetsAreNotChosenBesideANetworkThatIsNotRead(t *testing.T) {
	network := &stationv1alpha1.SiteNetwork{}
	_ = runtime.DefaultUnstructuredConverter.FromUnstructured(provisionTestNetwork().Object, network)
	for taken, want := range map[string]string{"": "10.200.0.0/16", " 10.200.0.0/16": "10.202.0.0/16", "10.200.0.0": ""} {
		p := &rlarkv1alpha1.ClusterProvision{ObjectMeta: metav1.ObjectMeta{Name: "rlark-east-gpu"}}
		err := allocateProvisionNetwork(network, p, []string{taken}, nil)
		if got := p.Status.Facts.PodSubnet; got != want || (err == nil) != (want != "") {
			t.Errorf("beside %q: %q %v, want %q", taken, got, err, want)
		}
	}
}

func TestAllocateTakesTheLowestFreeAddressAfterTheManagementMachine(t *testing.T) {
	network := &stationv1alpha1.SiteNetwork{}
	_ = runtime.DefaultUnstructuredConverter.FromUnstructured(provisionTestNetwork().Object, network)
	address, err := provisioning.AllocateAddress(network, []string{"10.254.240.4"})
	if err != nil || address != "10.254.240.5" {
		t.Fatalf("address = %s %v, want 10.254.240.5 (.1 is the management machine; .2 a name, .3 a node, .4 another provision)", address, err)
	}
}

func TestPrecheckReadsTheMachineAndRefusesWhatIsMissing(t *testing.T) {
	g := provisionGateway(t, provisionTestNetwork())
	machine := &fakeMachine{answers: map[string]string{"echo \"hostname=": strings.Join([]string{
		"hostname=bd-gpu-1", "os=Ubuntu 22.04.5 LTS", "kernel=6.8.0", "systemd=yes", "tar=yes", "curl=yes",
		"gpu=NVIDIA RTX PRO 6000", "gpu=NVIDIA RTX PRO 6000", "diskfree=" + "800000000000", "address=192.168.0.10",
		"route=192.168.0.0/24", "route=192.168.0.10/24", "route=127.0.0.1/8",
	}, "\n")}}
	p := &rlarkv1alpha1.ClusterProvision{}
	run := testProvisionRun(g, machine, p)
	readback, err := run.precheck(context.Background())
	if err == nil || !strings.Contains(err.Error(), "wireguard") {
		t.Fatalf("err = %v, want the missing wireguard module named", err)
	}
	facts := p.Status.Facts
	if facts.NodeName != "bd-gpu-1" || facts.PrivateAddress != "192.168.0.10" || len(facts.GPUs) != 1 || facts.GPUs[0].Count != 2 || !facts.CacheVolume {
		t.Fatalf("facts = %+v", facts)
	}
	if strings.Join(facts.Routes, ",") != "192.168.0.0/24" {
		t.Fatalf("routes = %v, want the machine's own network once, without loopback", facts.Routes)
	}
	if !strings.Contains(readback, "2 × NVIDIA RTX PRO 6000") {
		t.Fatalf("readback = %q", readback)
	}
	// curl is installed by the precheck itself; a machine where that failed stops here, not stages later.
	if !strings.Contains(machine.ran[0], "apt-get install -qy curl") {
		t.Fatal("the precheck installs a missing curl")
	}
	machine.answers["echo \"hostname="] = strings.Replace(machine.answers["echo \"hostname="], "curl=yes", "wireguard=yes", 1)
	if _, err := testProvisionRun(g, machine, &rlarkv1alpha1.ClusterProvision{}).precheck(context.Background()); err == nil || !strings.Contains(err.Error(), "curl") {
		t.Fatalf("err = %v, want the missing curl named", err)
	}
}

func TestBundleStreamsStationAPIsInstallerAndChecksWhatTheMachineHolds(t *testing.T) {
	g := provisionGateway(t, provisionTestNetwork())
	g.stationBootstrap = &fakeStationBootstrap{}
	key := strings.Repeat("k", 43) + "="
	ca := "-----BEGIN CERTIFICATE-----\nMIIB\n-----END CERTIFICATE-----\n"
	machine := &fakeMachine{answers: map[string]string{"installer.tar.new": "sha256=" + sha256Hex(fakeInstaller) + "\npublickey=" + key + "\nca=" + base64Std(ca)}}
	p := &rlarkv1alpha1.ClusterProvision{}
	run := testProvisionRun(g, machine, p)
	if _, err := run.bundle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if machine.stdin[0] != fakeInstaller || p.Status.Facts.PublicKey != key || p.Status.Facts.RegistryCA != ca {
		t.Fatalf("stdin %q facts %+v", machine.stdin, p.Status.Facts)
	}
	if !strings.Contains(machine.ran[1], "registry='registry.rlark.internal:5443'") || !strings.Contains(machine.ran[1], "certs.d/$registry/ca.crt") {
		t.Fatal("the registry's CA is read from the installer by the release's registry")
	}
	if !strings.Contains(machine.ran[1], "expect='"+sha256Hex(fakeInstaller)+"'") || !strings.Contains(machine.ran[1], `[ "$sum" = "$expect" ]`) || !strings.Contains(machine.ran[1], `echo "$sum" > "$bootstrap/bundle.sha256"`) {
		t.Fatal("the machine checks what it received against Station API's sha256 and marks the installer with it")
	}
	// A machine that holds Station API's installer already is not sent it again: it only makes its key.
	machine.ran, machine.stdin = nil, nil
	machine.answers[`install -m 755 "$bootstrap/bin/station-gateway"`] = "publickey=" + key + "\nca=" + base64Std(ca)
	readback, err := run.bundle(context.Background())
	if err != nil || len(machine.stdin) != 0 || strings.Contains(machine.ran[0], "installer.tar.new") || !strings.Contains(readback, "not sent again") {
		t.Fatalf("a machine with the installer: %v %q %q", err, machine.ran, readback)
	}
	// The machine's refusal of an installer that is not Station API's (unpack-installer.sh) stops the stage.
	p.Status.Facts.BundleSHA256 = ""
	refusing := &joinBox{answer: func(string) (string, error) {
		return "sha256=0000\n", errors.New("the installer received is not of sha256 " + sha256Hex(fakeInstaller))
	}}
	if _, err := testProvisionRun(g, refusing, p).bundle(context.Background()); err == nil || !strings.Contains(err.Error(), "is not of sha256") {
		t.Fatalf("err = %v, want the installer's mismatch", err)
	}
}

func TestDeclareAddsTheSiteItsNamesAndTheHubKeepingTheRest(t *testing.T) {
	fixture := provisionTestNetwork(map[string]interface{}{"clusterID": "rlark-baidu-gpu", "nodeName": "bd-gpu-1", "config": "{}"})
	fixture.SetUID("network-uid")
	p := &rlarkv1alpha1.ClusterProvision{
		ObjectMeta: metav1.ObjectMeta{Name: "rlark-baidu-gpu", UID: "provision-uid"},
		Spec:       rlarkv1alpha1.ClusterProvisionSpec{Site: "baidu", Machine: &rlarkv1alpha1.ClusterProvisionMachine{SSHMachine: rlarkv1alpha1.SSHMachine{Address: "1.2.3.4", Port: 8023, User: "root"}, TunnelEndpoint: "1.2.3.4:8100"}},
		Status: rlarkv1alpha1.ClusterProvisionStatus{Facts: rlarkv1alpha1.ClusterProvisionFacts{
			NodeName: "bd-gpu-1", MachineFacts: rlarkv1alpha1.MachineFacts{PrivateAddress: "192.168.0.10", PublicKey: "KEY"}, Routes: []string{"10.200.0.0/16"},
		}},
	}
	g := provisionGateway(t, fixture, p.DeepCopy())
	run := testProvisionRun(g, nil, p)
	readback, err := run.declare(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	facts := p.Status.Facts
	if facts.TunnelAddress != "10.254.240.5" || facts.ControlPlaneName != "cp.rlark-baidu-gpu.rlark.internal" || facts.PodSubnet != "10.202.0.0/16" || facts.ServiceSubnet != "10.203.0.0/16" {
		t.Fatalf("facts = %+v (the admission's 10.254.240.4 and the machine's own 10.200.0.0/16 are avoided)", facts)
	}
	if !strings.Contains(readback, "status.declared") {
		t.Fatalf("readback = %q", readback)
	}
	network, _ := g.siteNetwork(context.Background())
	if provisioning.NameAddress(network.Spec.Names, facts.ControlPlaneName) != "10.254.240.5" || provisioning.NameAddress(network.Spec.Names, "rlark-server") != "10.254.240.1" || provisioning.SiteOf(network, "rlark-baidu-gpu") != "baidu" || provisioning.SiteOf(network, "rlark-local-dev-gpu") != "office" {
		t.Fatalf("names and sites = %v", network.Spec)
	}
	site := network.Spec.Sites[1]
	if !site.Mesh {
		t.Fatalf("the new site %v is not a mesh: its later hubs would not reach the control plane on its first hub's tunnel", site)
	}
	if len(site.Names) != 1 || site.Names[0].Address != "10.0.2.57" {
		t.Fatalf("the new site's registry name = %v, want origin's address", site.Names)
	}
	hub := network.Spec.Nodes[1]
	// Behind one address its cloud forwards UDP 8100 to it: it listens there, other sites dial the address's 8100,
	// its own site its private address.
	want := []stationv1alpha1.SiteNetworkEndpoint{{Address: "1.2.3.4:8100", Scope: "Public"}, {Address: "192.168.0.10:8100", Scope: "Site"}}
	if hub.NodeAddress != "192.168.0.10" || hub.PublicKey != "KEY" || hub.Role != "Hub" || hub.ListenPort != 8100 || !slices.Equal(hub.Endpoints, want) {
		t.Fatalf("hub = %v", hub)
	}
	// Done again, nothing is added twice.
	if _, err := run.declare(context.Background()); err != nil {
		t.Fatal(err)
	}
	network, _ = g.siteNetwork(context.Background())
	if len(network.Spec.Nodes) != 2 || len(network.Spec.Sites) != 2 || len(network.Spec.Names) != 4 {
		t.Fatalf("declared twice: %v", network.Spec)
	}
}

// Another machine declared between the read and the write takes the address this making chose: it chooses again.
func TestDeclareChoosesAnotherAddressWhenItsChoiceWasTakenMeanwhile(t *testing.T) {
	fixture := provisionTestNetwork(map[string]interface{}{"clusterID": "rlark-baidu-gpu", "nodeName": "bd-gpu-1", "config": "{}"})
	fixture.SetUID("network-uid")
	p := &rlarkv1alpha1.ClusterProvision{
		ObjectMeta: metav1.ObjectMeta{Name: "rlark-baidu-gpu", UID: "provision-uid"},
		Spec:       rlarkv1alpha1.ClusterProvisionSpec{Site: "baidu", Machine: &rlarkv1alpha1.ClusterProvisionMachine{SSHMachine: rlarkv1alpha1.SSHMachine{Address: "1.2.3.4"}, TunnelEndpoint: "1.2.3.4:51820"}},
		Status:     rlarkv1alpha1.ClusterProvisionStatus{Facts: rlarkv1alpha1.ClusterProvisionFacts{NodeName: "bd-gpu-1", MachineFacts: rlarkv1alpha1.MachineFacts{PublicKey: "KEY"}}},
	}
	g := provisionGateway(t, fixture, p.DeepCopy())
	station := g.stationClient.(*dynamicfake.FakeDynamicClient)
	raced := false
	station.PrependReactor("update", "sitenetworks", func(ktesting.Action) (bool, runtime.Object, error) {
		if raced {
			return false, nil, nil
		}
		raced = true
		theirs := fixture.DeepCopy()
		nodes, _, _ := unstructured.NestedSlice(theirs.Object, "spec", "nodes")
		nodes = append(nodes, map[string]interface{}{"clusterID": "rlark-local-dev-gpu", "nodeName": "other", "role": "Hub", "address": "10.254.240.5", "publicKey": "OTHER"})
		_ = unstructured.SetNestedSlice(theirs.Object, nodes, "spec", "nodes")
		if err := station.Tracker().Update(stationidentity.SiteNetworkGVR, theirs, "station-system"); err != nil {
			t.Error(err)
		}
		return true, nil, apierrors.NewConflict(stationidentity.SiteNetworkGVR.GroupResource(), "default", errors.New("changed"))
	})
	if _, err := testProvisionRun(g, nil, p).declare(context.Background()); err != nil {
		t.Fatal(err)
	}
	network, _ := g.siteNetwork(context.Background())
	own, _ := provisioning.DeclaredNode(network, "rlark-baidu-gpu", "bd-gpu-1")
	if own.Address != "10.254.240.6" || p.Status.Facts.TunnelAddress != own.Address || len(network.Spec.Nodes) != 3 {
		t.Fatalf("the making is at %q (facts %q), want 10.254.240.6: the other machine has 10.254.240.5", own.Address, p.Status.Facts.TunnelAddress)
	}
}

// Clusters made at the same time each get an address and subnets of their own.
func TestDeclareGivesClustersMadeTogetherDifferentNetworks(t *testing.T) {
	fixture := provisionTestNetwork()
	fixture.SetUID("network-uid")
	making := func(name string) *rlarkv1alpha1.ClusterProvision {
		return &rlarkv1alpha1.ClusterProvision{
			ObjectMeta: metav1.ObjectMeta{Name: "rlark-" + name + "-gpu", UID: types.UID(name)},
			Spec:       rlarkv1alpha1.ClusterProvisionSpec{Site: name},
			Status:     rlarkv1alpha1.ClusterProvisionStatus{Facts: rlarkv1alpha1.ClusterProvisionFacts{NodeName: name + "-01"}},
		}
	}
	makings := []*rlarkv1alpha1.ClusterProvision{making("east"), making("west"), making("north")}
	g := provisionGateway(t, fixture, makings[0].DeepCopy(), makings[1].DeepCopy(), makings[2].DeepCopy())
	var wait sync.WaitGroup
	for _, p := range makings {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if _, err := testProvisionRun(g, nil, p).declare(context.Background()); err != nil {
				t.Error(err)
			}
		}()
	}
	wait.Wait()
	holder := map[string]string{}
	for _, p := range makings {
		facts := p.Status.Facts
		for _, held := range []string{facts.TunnelAddress, facts.PodSubnet, facts.ServiceSubnet} {
			if held == "" || holder[held] != "" {
				t.Errorf("%s has %q, which %q has too", p.Name, held, holder[held])
			}
			holder[held] = p.Name
		}
	}
}

// A private endpoint is dialled only on its own network: other sites there reach it and are reached, a cloud's hubs
// never dial it.
func TestDeclarePrivateEndpointReachesTheSitesOnItsNetwork(t *testing.T) {
	fixture := provisionTestNetwork(map[string]interface{}{"clusterID": "rlark-dev-gpu", "nodeName": "dev-1", "config": "{}"})
	fixture.SetUID("network-uid")
	nodes, _, _ := unstructured.NestedSlice(fixture.Object, "spec", "nodes")
	nodes[0].(map[string]interface{})["clusterID"] = "rlark-local-dev-gpu"
	nodes[0].(map[string]interface{})["endpoints"] = []interface{}{map[string]interface{}{"address": "192.168.60.173:51820", "scope": "Site"}}
	_ = unstructured.SetNestedSlice(fixture.Object, nodes, "spec", "nodes")
	p := &rlarkv1alpha1.ClusterProvision{
		ObjectMeta: metav1.ObjectMeta{Name: "rlark-dev-gpu", UID: "provision-uid"},
		Spec:       rlarkv1alpha1.ClusterProvisionSpec{Site: "dev", Machine: &rlarkv1alpha1.ClusterProvisionMachine{SSHMachine: rlarkv1alpha1.SSHMachine{Address: "192.168.60.171", Port: 22, User: "ops"}, TunnelEndpoint: "192.168.60.171:51820"}},
		Status: rlarkv1alpha1.ClusterProvisionStatus{Facts: rlarkv1alpha1.ClusterProvisionFacts{
			NodeName: "dev-1", MachineFacts: rlarkv1alpha1.MachineFacts{PrivateAddress: "192.168.60.171", PublicKey: "KEY"}, Routes: []string{"172.17.0.0/16", "192.168.60.0/24"},
		}},
	}
	g := provisionGateway(t, fixture, p.DeepCopy())
	for range 2 {
		if _, err := testProvisionRun(g, nil, p).declare(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	network, _ := g.siteNetwork(context.Background())
	hub := network.Spec.Nodes[1]
	if len(hub.Endpoints) != 1 || hub.Endpoints[0].Scope != "Site" || hub.NodeAddress != "" {
		t.Fatalf("hub = %v", hub)
	}
	for _, site := range network.Spec.Sites {
		want := map[string]string{"office": "dev", "dev": "office"}[site.Name]
		if len(site.Reaches) != 1 || site.Reaches[0] != want {
			t.Fatalf("site %v", site)
		}
	}
}

// A machine behind a router on a routed LAN: the Gateway logged in at the router's address, so the management
// machine's site reaches the endpoint the router forwards there, though no hub shares the machine's own subnet.
func TestDeclareRouterForwardedEndpointReachesTheManagementSite(t *testing.T) {
	for _, tc := range []struct {
		endpoint string
		reach    bool
	}{{"192.168.61.70:40000", true}, {"192.168.61.71:40000", false}} {
		fixture := provisionTestNetwork(map[string]interface{}{"clusterID": "rlark-encode", "nodeName": "encode-1", "config": "{}"})
		fixture.SetUID("network-uid")
		nodes, _, _ := unstructured.NestedSlice(fixture.Object, "spec", "nodes")
		nodes = append(nodes, map[string]interface{}{"clusterID": "rlark-local-dev-gpu", "nodeName": "server008", "role": "Hub", "address": "10.254.240.1",
			"endpoints": []interface{}{map[string]interface{}{"address": "192.168.60.173:51820", "scope": "Site"}}})
		_ = unstructured.SetNestedSlice(fixture.Object, nodes, "spec", "nodes")
		p := &rlarkv1alpha1.ClusterProvision{
			ObjectMeta: metav1.ObjectMeta{Name: "rlark-encode", UID: "provision-uid"},
			Spec:       rlarkv1alpha1.ClusterProvisionSpec{Site: "encode", Machine: &rlarkv1alpha1.ClusterProvisionMachine{SSHMachine: rlarkv1alpha1.SSHMachine{Address: "192.168.61.70", Port: 12000, User: "ops"}, TunnelEndpoint: tc.endpoint}},
			Status: rlarkv1alpha1.ClusterProvisionStatus{Facts: rlarkv1alpha1.ClusterProvisionFacts{
				NodeName: "encode-1", MachineFacts: rlarkv1alpha1.MachineFacts{PrivateAddress: "192.168.31.64", PublicKey: "KEY"}, Routes: []string{"192.168.31.0/24"},
			}},
		}
		g := provisionGateway(t, fixture, p.DeepCopy())
		if _, err := testProvisionRun(g, nil, p).declare(context.Background()); err != nil {
			t.Fatal(err)
		}
		network, _ := g.siteNetwork(context.Background())
		for _, site := range network.Spec.Sites {
			want := map[string]string{"office": "encode", "encode": "office"}[site.Name]
			if got := slices.Equal(site.Reaches, []string{want}); got != tc.reach {
				t.Fatalf("endpoint %s: site %v", tc.endpoint, site)
			}
		}
	}
}

func TestDeclareRefusesASiteThatIsTaken(t *testing.T) {
	g := provisionGateway(t, provisionTestNetwork())
	p := &rlarkv1alpha1.ClusterProvision{ObjectMeta: metav1.ObjectMeta{Name: "rlark-office-gpu"}, Spec: rlarkv1alpha1.ClusterProvisionSpec{Site: "office"},
		Status: rlarkv1alpha1.ClusterProvisionStatus{Facts: rlarkv1alpha1.ClusterProvisionFacts{NodeName: "x", PodSubnet: "10.202.0.0/16"}}}
	if _, err := testProvisionRun(g, nil, p).declare(context.Background()); err == nil || !strings.Contains(err.Error(), "already has a site office") {
		t.Fatalf("err = %v", err)
	}
}

// withProvisionStages replaces the stages' work for a test.
func withProvisionStages(t *testing.T, stages map[string]func(*provisionRun, context.Context) (string, error)) {
	t.Helper()
	saved := provisionStageFuncs
	provisionStageFuncs = stages
	t.Cleanup(func() { provisionStageFuncs = saved })
}

func provisionCall(t *testing.T, g *Service, method, path, name, body string) (int, map[string]any) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set(authSubjectKey, "alice"); c.Next() })
	router.GET("/cluster-provisions/:name", g.HandleGetClusterProvision)
	router.POST("/cluster-provisions", g.HandleCreateClusterProvision)
	router.POST("/cluster-provisions/:name/retry", g.HandleRetryClusterProvision)
	router.POST("/cluster-provisions/:name/code", g.HandleClusterProvisionCode)
	router.POST("/cluster-provisions/:name/clear", g.HandleClearClusterProvision)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(method, path, bytes.NewBufferString(body)))
	var out map[string]any
	_ = json.Unmarshal(recorder.Body.Bytes(), &out)
	return recorder.Code, out
}

func waitProvision(t *testing.T, g *Service, name string) *rlarkv1alpha1.ClusterProvision {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		_, running := g.provisions.names.Load(name)
		if !running {
			p, err := g.kubeClient.RlinfV1alpha1().ClusterProvisions().Get(context.Background(), name, metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			return p
		}
	}
	t.Fatal("the making did not end")
	return nil
}

func TestAMakingStopsAtTheStageThatFailsAndARetryGoesOnFromIt(t *testing.T) {
	g := provisionGateway(t, provisionTestNetwork())
	var ran []string
	var passwords []string
	failAt := stageControlPlane
	stages := map[string]func(*provisionRun, context.Context) (string, error){}
	for _, name := range provisionStages {
		stages[name] = func(r *provisionRun, _ context.Context) (string, error) {
			p := r.p
			ran = append(ran, name)
			passwords = append(passwords, string(r.password))
			if name == stageDeclare {
				p.Status.Facts.TunnelAddress = "10.254.240.5"
			}
			if name == failAt {
				return "half", errors.New("kubeadm init failed: port 6443 is in use")
			}
			return name + " read back", nil
		}
	}
	withProvisionStages(t, stages)

	for _, refused := range []string{
		`{"type":"gpu","site":"baidu","address":"1.2.3.4","user":"root","password":"s3cret","tunnel_endpoint":"1.2.3.4"}`,
		`{"type":"gpu","site":"baidu","address":"gpu-1.example","user":"root","password":"s3cret"}`,
	} {
		if code, body := provisionCall(t, g, http.MethodPost, "/cluster-provisions", "", refused); code != http.StatusBadRequest {
			t.Fatalf("create %s = %d %v, want 400: a tunnel endpoint is an IPv4 ip:port", refused, code, body)
		}
	}
	code, body := provisionCall(t, g, http.MethodPost, "/cluster-provisions", "", `{"type":"gpu","site":"baidu","address":"1.2.3.4","user":"root","password":"s3cret"}`)
	if code != http.StatusCreated {
		t.Fatalf("create = %d %v", code, body)
	}
	p := waitProvision(t, g, "rlark-baidu-gpu")
	if p.Spec.Machine.TunnelEndpoint != "1.2.3.4:51820" {
		t.Fatalf("tunnel endpoint %q, want the address at 51820", p.Spec.Machine.TunnelEndpoint)
	}
	if p.Status.Phase != rlarkv1alpha1.ClusterProvisionFailed || p.Status.Stage != stageControlPlane || p.Status.Facts.TunnelAddress != "10.254.240.5" {
		t.Fatalf("status = %+v", p.Status)
	}
	stage := p.Status.Stages[3]
	if stage.State != rlarkv1alpha1.ClusterProvisionStageFailed || stage.Message != "kubeadm init failed: port 6443 is in use" || stage.Readback != "half" || p.Status.Stages[2].State != rlarkv1alpha1.ClusterProvisionStageDone || p.Status.Stages[4].State != rlarkv1alpha1.ClusterProvisionStagePending {
		t.Fatalf("stages = %+v", p.Status.Stages)
	}
	stored, _ := json.Marshal(p)
	if strings.Contains(string(stored), "s3cret") || p.Spec.RequestedBy != "alice" {
		t.Fatalf("the password is in the object, or the requester is not: %s", stored)
	}

	failAt, ran, passwords = "", nil, nil
	if code, body := provisionCall(t, g, http.MethodPost, "/cluster-provisions/rlark-baidu-gpu/retry", "", `{"password":"s3cret","user":"ops"}`); code != http.StatusAccepted {
		t.Fatalf("retry = %d %v", code, body)
	}
	p = waitProvision(t, g, "rlark-baidu-gpu")
	if p.Spec.Machine.User != "ops" {
		t.Fatalf("the retry's account is %q, want ops", p.Spec.Machine.User)
	}
	if p.Status.Phase != rlarkv1alpha1.ClusterProvisionSucceeded || strings.Join(ran, ",") != "control-plane,agent,station,addons,accept" || passwords[0] != "s3cret" {
		t.Fatalf("phase %s ran %v", p.Status.Phase, ran)
	}
	for _, stage := range p.Status.Stages {
		if stage.State != rlarkv1alpha1.ClusterProvisionStageDone || stage.Readback != stage.Name+" read back" {
			t.Fatalf("stage %+v", stage)
		}
	}
	if code, _ := provisionCall(t, g, http.MethodPost, "/cluster-provisions/rlark-baidu-gpu/retry", "", `{"password":"x"}`); code != http.StatusConflict {
		t.Fatalf("a retry of a finished making = %d, want 409", code)
	}
}

// The management API is away when a stage ends: the stage's end and its facts are written once it is back, and the
// making is not left Running with nothing running.
func TestAStagesEndIsWrittenOnceTheManagementAPIIsBack(t *testing.T) {
	g := provisionGateway(t, provisionTestNetwork(), &rlarkv1alpha1.ClusterProvision{ObjectMeta: metav1.ObjectMeta{Name: "rlark-baidu-gpu"}, Status: rlarkv1alpha1.ClusterProvisionStatus{StagedRunStatus: newStagedRunStatus(provisionStages)}})
	refusals := 0
	g.kubeClient.(*clientset.Clientset).PrependReactor("get", "clusterprovisions", func(ktesting.Action) (bool, runtime.Object, error) {
		if refusals > 0 {
			refusals--
			return true, nil, errors.New("connect: connection refused")
		}
		return false, nil, nil
	})
	withProvisionStages(t, map[string]func(*provisionRun, context.Context) (string, error){
		stagePrecheck: func(r *provisionRun, _ context.Context) (string, error) {
			p := r.p
			refusals, p.Status.Facts.NodeName = 3, "gpu-1"
			return "", errors.New("the machine has no wireguard")
		},
	})
	g.newProvisionRun("rlark-baidu-gpu", "").run(context.Background(), stagePrecheck)
	p, err := g.kubeClient.RlinfV1alpha1().ClusterProvisions().Get(context.Background(), "rlark-baidu-gpu", metav1.GetOptions{})
	if err != nil || p.Status.Phase != rlarkv1alpha1.ClusterProvisionFailed || p.Status.Facts.NodeName != "gpu-1" {
		t.Fatalf("status = %+v %v, want the failed stage and its facts", p.Status, err)
	}
}

func TestCreateRefusesATakenSiteOrClusterAndAMissingRelease(t *testing.T) {
	g := provisionGateway(t, provisionTestNetwork(), &rlarkv1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "rlark-ksyun-gpu"}})
	for body, want := range map[string]int{
		`{"type":"gpu","site":"office","address":"1.2.3.4","user":"root","password":"p"}`:                  http.StatusConflict,
		`{"type":"gpu","site":"ksyun","address":"1.2.3.4","user":"root","password":"p"}`:                   http.StatusConflict,
		`{"type":"gpu","site":"baidu","cluster":"baidu","address":"1.2.3.4","user":"root","password":"p"}`: http.StatusBadRequest,
		`{"type":"gpu","site":"baidu","address":"1.2.3.4","user":"root"}`:                                  http.StatusBadRequest,
		`{"type":"gpu","site":"Baidu","address":"1.2.3.4","user":"root","password":"p"}`:                   http.StatusBadRequest,
		`{"type":"gpu","site":"baidu","address":"root@1.2.3.4","user":"root","password":"p"}`:              http.StatusBadRequest,
	} {
		if code, out := provisionCall(t, g, http.MethodPost, "/cluster-provisions", "", body); code != want {
			t.Errorf("%s = %d %v, want %d", body, code, out, want)
		}
	}
	_ = g.rawClient.CoreV1().ConfigMaps(release.RecordNamespace).Delete(context.Background(), release.RecordName, metav1.DeleteOptions{})
	if code, out := provisionCall(t, g, http.MethodPost, "/cluster-provisions", "", `{"type":"gpu","site":"baidu","address":"1.2.3.4","user":"root","password":"p"}`); code != http.StatusServiceUnavailable || !strings.Contains(out["message"].(string), "release record") {
		t.Fatalf("without a release record = %d %v", code, out)
	}
}

func TestAMakingRunningWhenTheGatewayStartsIsMarkedStopped(t *testing.T) {
	status := rlarkv1alpha1.ClusterProvisionStatus{StagedRunStatus: newStagedRunStatus(provisionStages)}
	setStage(&status.StagedRunStatus, stageAgent, rlarkv1alpha1.ClusterProvisionStageRunning, "", "")
	g := provisionGateway(t, provisionTestNetwork(), &rlarkv1alpha1.ClusterProvision{ObjectMeta: metav1.ObjectMeta{Name: "rlark-baidu-gpu"}, Status: status})
	if err := g.InterruptProvisions(context.Background()); err != nil {
		t.Fatal(err)
	}
	p, _ := g.kubeClient.RlinfV1alpha1().ClusterProvisions().Get(context.Background(), "rlark-baidu-gpu", metav1.GetOptions{})
	if p.Status.Phase != rlarkv1alpha1.ClusterProvisionFailed || p.Status.Stage != stageAgent || !strings.Contains(p.Status.Stages[4].Message, "Gateway restarted") {
		t.Fatalf("status = %+v", p.Status)
	}
}

func TestStationMemberSecretNameIsStationControllers(t *testing.T) {
	// The name station-controller looks a cluster's credentials up by (base32 of the first 10 bytes of its SHA-256).
	if got := memberclient.SecretName("rlark-baidu-gpu"); got != "station-member-accwi2jhtyczaq3d" {
		t.Fatalf("name = %s", got)
	}
}

func TestControlPlaneScriptGivesTheInstallerTheChoicesAndTheCacheVolume(t *testing.T) {
	facts := rlarkv1alpha1.ClusterProvisionFacts{NodeName: "bd-gpu-1", ControlPlaneName: "cp.rlark-baidu-gpu.rlark.internal", PodSubnet: "10.202.0.0/16", ServiceSubnet: "10.203.0.0/16"}
	script := provisioning.ControlPlaneScript(facts)
	if !strings.Contains(script, "export CONTROL_PLANE_NAME='cp.rlark-baidu-gpu.rlark.internal' POD_SUBNET='10.202.0.0/16' SERVICE_SUBNET='10.203.0.0/16' NODE_NAME='bd-gpu-1' WORKLOADS='yes'\n") || !strings.Contains(script, "\n./station-bootstrap control-plane 2>&1\n") || strings.Contains(script, "NODE_VOLUMES") {
		t.Fatal(script)
	}
	facts.CacheVolume = true
	if !strings.Contains(provisioning.ControlPlaneScript(facts), "NODE_VOLUMES='"+provisioning.CacheVolume+"'") {
		t.Fatal("a machine with room for the cache gets its volume")
	}
}

func sha256Hex(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func base64Std(text string) string { return base64.StdEncoding.EncodeToString([]byte(text)) }

// A making that stopped half way holds the site, the cluster's name and the machine, as nb260706069's half join held
// its key (11-16): a new making of the name is refused and says what is left. Clearing it puts the machine back
// (the installer's own undo, the tunnel), deletes the Cluster it listed and the credentials, takes its declarations
// out of the SiteNetwork keeping every other, and deletes the record; the name can then be made again.
func TestAMakingThatStoppedIsClearedAndItsNameMadeAgain(t *testing.T) {
	network := provisionTestNetwork()
	network.SetUID("original-network")
	network.SetAnnotations(map[string]string{siteProvisionAnnotation("rlark-baidu-gpu"): siteProvisionReceipt("provision", "original-network", "cp.rlark-baidu-gpu.rlark.internal", "gpu-1", "10.254.240.6", "key", "baidu")})
	spec := network.Object["spec"].(map[string]interface{})
	spec["sites"] = append(spec["sites"].([]interface{}), map[string]interface{}{"name": "baidu", "clusters": []interface{}{"rlark-baidu-gpu"}, "reaches": []interface{}{"office"}})
	spec["sites"].([]interface{})[0].(map[string]interface{})["reaches"] = []interface{}{"baidu"}
	spec["names"] = append(spec["names"].([]interface{}), map[string]interface{}{"name": "cp.rlark-baidu-gpu.rlark.internal", "address": "10.254.240.6"})
	spec["nodes"] = append(spec["nodes"].([]interface{}), map[string]interface{}{"clusterID": "rlark-baidu-gpu", "nodeName": "gpu-1", "role": "Hub", "address": "10.254.240.6", "publicKey": "key"})
	stopped := &rlarkv1alpha1.ClusterProvision{
		ObjectMeta: metav1.ObjectMeta{Name: "rlark-baidu-gpu", UID: "provision", Annotations: map[string]string{provisionClusterReceipt: "original-cluster"}},
		Spec:       rlarkv1alpha1.ClusterProvisionSpec{Site: "baidu", Machine: &rlarkv1alpha1.ClusterProvisionMachine{SSHMachine: rlarkv1alpha1.SSHMachine{Address: "1.2.3.4", Port: 22, User: "root"}}},
		Status: rlarkv1alpha1.ClusterProvisionStatus{StagedRunStatus: rlarkv1alpha1.StagedRunStatus{Phase: rlarkv1alpha1.ClusterProvisionFailed, Stage: stageAgent, HostKey: "SHA256:first", Stages: []rlarkv1alpha1.ClusterProvisionStage{{Name: stagePrecheck, State: rlarkv1alpha1.ClusterProvisionStageDone}, {Name: stageBundle, State: rlarkv1alpha1.ClusterProvisionStageDone},
			{Name: stageControlPlane, State: rlarkv1alpha1.ClusterProvisionStageDone}, {Name: stageAgent, State: rlarkv1alpha1.ClusterProvisionStageFailed}}}, Facts: rlarkv1alpha1.ClusterProvisionFacts{NodeName: "gpu-1", TunnelAddress: "10.254.240.6", MachineFacts: rlarkv1alpha1.MachineFacts{PublicKey: "key"}}},
	}
	g := provisionGateway(t, network, stopped, &rlarkv1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "rlark-baidu-gpu", UID: "original-cluster", Annotations: map[string]string{ownership.ProvisionUID: "provision"}}})
	ctx := context.Background()
	secrets := g.rawClient.CoreV1().Secrets(stationmember.CredentialNamespace)
	credential := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: memberclient.SecretName("rlark-baidu-gpu"), Namespace: stationmember.CredentialNamespace,
		UID: "original-credential", ResourceVersion: "1", Annotations: map[string]string{ownership.ProvisionUID: "provision"}}}
	if _, err := secrets.Create(ctx, credential, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := ownership.WriteCredential(ctx, secrets, credential, "provision"); err != nil {
		t.Fatal(err)
	}
	for _, object := range []*unstructured.Unstructured{
		{Object: map[string]interface{}{"apiVersion": "station.rlark.io/v1alpha1", "kind": "NetworkEnrollment", "metadata": map[string]interface{}{"name": "gpu-1", "namespace": "rlark-baidu-gpu"},
			"spec": map[string]interface{}{"nodeUID": "earlier"}}},
		{Object: map[string]interface{}{"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeAdmission", "metadata": map[string]interface{}{"name": "gpu-2", "namespace": "rlark-baidu-gpu"},
			"spec": map[string]interface{}{"publicKey": "second"}}},
	} {
		resource := stationidentity.NetworkEnrollmentGVR
		if object.GetKind() == "NodeAdmission" {
			resource = stationidentity.NodeAdmissionGVR
		}
		if _, err := g.stationClient.Resource(resource).Namespace("rlark-baidu-gpu").Create(ctx, object, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	machine := &fakeMachine{answers: map[string]string{"control-plane undo": "12:00:00 the control plane is removed\nDone.\ncleared=yes"}}
	var shown string
	g.provisionDial = func(_ context.Context, login provisioning.Login) (provisioning.Machine, string, error) {
		shown = login.HostKey
		return machine, login.HostKey, nil
	}

	if code, out := provisionCall(t, g, http.MethodPost, "/cluster-provisions", "", `{"type":"gpu","site":"baidu","address":"1.2.3.4","user":"root","password":"p"}`); code != http.StatusConflict || !strings.Contains(out["message"].(string), "clear it") {
		t.Fatalf("a new making over one that is left = %d %v", code, out)
	}
	if code, _ := provisionCall(t, g, http.MethodPost, "/cluster-provisions/rlark-baidu-gpu/clear", "", `{}`); code != http.StatusBadRequest {
		t.Fatalf("clearing a making that reached the machine, without its password = %d, want 400", code)
	}
	code, out := provisionCall(t, g, http.MethodPost, "/cluster-provisions/rlark-baidu-gpu/clear", "", `{"password":"p"}`)
	if code != http.StatusOK || len(out["steps"].([]interface{})) != 5 {
		t.Fatalf("clear = %d %v", code, out)
	}
	if shown != "SHA256:first" || len(machine.ran) != 1 || len(machine.keys) != 1 || !machine.closed {
		t.Fatalf("the machine: host key %q, scripts %d, login key %q, closed %v", shown, len(machine.ran), machine.keys, machine.closed)
	}
	if _, err := g.kubeClient.RlinfV1alpha1().Clusters().Get(ctx, "rlark-baidu-gpu", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("the Cluster the making listed: %v", err)
	}
	if _, err := g.rawClient.CoreV1().Secrets(stationmember.CredentialNamespace).Get(ctx, memberclient.SecretName("rlark-baidu-gpu"), metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("Station's member credential: %v", err)
	}
	if left, _ := g.stationClient.Resource(stationidentity.NetworkEnrollmentGVR).Namespace("rlark-baidu-gpu").List(ctx, metav1.ListOptions{}); len(left.Items) != 1 {
		t.Fatalf("the cluster's site node records must stay without provenance: %d", len(left.Items))
	}
	if left, _ := g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace("rlark-baidu-gpu").List(ctx, metav1.ListOptions{}); len(left.Items) != 1 {
		t.Fatalf("the cluster's admissions must stay without provenance: %d", len(left.Items))
	}
	if _, err := g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace("rlark-local-dev-gpu").Get(ctx, "s1u-01-x86", metav1.GetOptions{}); err != nil {
		t.Fatalf("another cluster's admission must stay: %v", err)
	}
	after, err := g.siteNetwork(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if provisioning.HasSite(after, "baidu") || provisioning.NameAddress(after.Spec.Names, "cp.rlark-baidu-gpu.rlark.internal") != "" || len(after.Spec.Nodes) != 1 || !provisioning.HasSite(after, "office") || provisioning.NameAddress(after.Spec.Names, provisioning.OriginName) == "" {
		t.Fatalf("the SiteNetwork after clearing: %v", after.Spec)
	}
	if len(after.Spec.Sites[0].Reaches) != 0 {
		t.Fatalf("office still reaches the cleared site: %v", after.Spec.Sites[0])
	}
	if _, err := g.kubeClient.RlinfV1alpha1().ClusterProvisions().Get(ctx, "rlark-baidu-gpu", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("the record of the making: %v", err)
	}
}

// A making that stopped before the control plane has only RLark's login key on its machine: clearing with the password
// takes the key off, leaving every other, and runs nothing else there.
func TestClearingAMakingWithoutAControlPlaneTakesTheLoginKeyOff(t *testing.T) {
	g := provisionGateway(t, provisionTestNetwork(), &rlarkv1alpha1.ClusterProvision{
		ObjectMeta: metav1.ObjectMeta{Name: "rlark-baidu-gpu", UID: "provision"},
		Spec:       rlarkv1alpha1.ClusterProvisionSpec{Site: "baidu", Machine: &rlarkv1alpha1.ClusterProvisionMachine{SSHMachine: rlarkv1alpha1.SSHMachine{Address: "1.2.3.4", Port: 22, User: "root"}}},
		Status:     rlarkv1alpha1.ClusterProvisionStatus{StagedRunStatus: rlarkv1alpha1.StagedRunStatus{Phase: rlarkv1alpha1.ClusterProvisionFailed, Stage: stageDeclare, HostKey: "SHA256:first", Stages: newStagedRunStatus(provisionStages).Stages}},
	})
	machine := &fakeMachine{}
	g.provisionDial = func(_ context.Context, login provisioning.Login) (provisioning.Machine, string, error) {
		return machine, login.HostKey, nil
	}
	code, out := provisionCall(t, g, http.MethodPost, "/cluster-provisions/rlark-baidu-gpu/clear", "", `{"password":"p"}`)
	if code != http.StatusOK || len(machine.ran) != 0 || len(machine.keys) != 1 || !strings.Contains(out["steps"].([]interface{})[0].(string), "no control plane") {
		t.Fatalf("clear = %d %v; ran %q, login key %q", code, out, machine.ran, machine.keys)
	}
	authorized := filepath.Join(t.TempDir(), "authorized_keys")
	if err := os.WriteFile(authorized, []byte("ssh-ed25519 AAAA alice\nssh-ed25519 BBBB rlark-login\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sh", "-c", strings.ReplaceAll(machine.keys[0], "/root/.ssh/authorized_keys", authorized)).CombinedOutput(); err != nil {
		t.Fatalf("%s %v", out, err)
	}
	if left, _ := os.ReadFile(authorized); string(left) != "ssh-ed25519 AAAA alice\n" {
		t.Fatalf("left %q", left)
	}
}

// A cluster that was made and is listed is not cleared from under it; a machine that is gone is not logged in to.
func TestClearingLeavesAListedClusterAndAMachineThatIsGone(t *testing.T) {
	made := &rlarkv1alpha1.ClusterProvision{ObjectMeta: metav1.ObjectMeta{Name: "rlark-baidu-gpu", UID: "legacy-provision"}, Spec: rlarkv1alpha1.ClusterProvisionSpec{Site: "baidu"},
		Status: rlarkv1alpha1.ClusterProvisionStatus{StagedRunStatus: rlarkv1alpha1.StagedRunStatus{Phase: rlarkv1alpha1.ClusterProvisionSucceeded, Stages: []rlarkv1alpha1.ClusterProvisionStage{{Name: stageBundle, State: rlarkv1alpha1.ClusterProvisionStageDone}}}}}
	g := provisionGateway(t, provisionTestNetwork(), made, &rlarkv1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: "rlark-baidu-gpu"}})
	g.provisionDial = func(context.Context, provisioning.Login) (provisioning.Machine, string, error) {
		t.Fatal("a machine that is gone is not logged in to")
		return nil, "", nil
	}
	if code, out := provisionCall(t, g, http.MethodPost, "/cluster-provisions/rlark-baidu-gpu/clear", "", `{"machine_gone":true}`); code != http.StatusConflict {
		t.Fatalf("clearing a listed cluster's making = %d %v, want 409", code, out)
	}
	_ = g.kubeClient.RlinfV1alpha1().Clusters().Delete(context.Background(), "rlark-baidu-gpu", metav1.DeleteOptions{})
	if code, out := provisionCall(t, g, http.MethodPost, "/cluster-provisions/rlark-baidu-gpu/clear", "", `{"machine_gone":true}`); code != http.StatusOK {
		t.Fatalf("clearing what a deleted cluster's making left = %d %v", code, out)
	}
}

func TestRetryRejectsUnknownProvisioningStage(t *testing.T) {
	const name = "rlark-test-gpu"
	g := provisionGateway(t, provisionTestNetwork(), &rlarkv1alpha1.ClusterProvision{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Status:     rlarkv1alpha1.ClusterProvisionStatus{StagedRunStatus: rlarkv1alpha1.StagedRunStatus{Phase: rlarkv1alpha1.ClusterProvisionFailed, Stage: "unknown"}},
	})
	if code, out := provisionCall(t, g, http.MethodPost, "/cluster-provisions/"+name+"/retry", name, `{"password":"fixture"}`); code != http.StatusConflict {
		t.Fatalf("retry = %d %v", code, out)
	}
}

func TestClearClusterRejectsReplacementAndLegacyRecord(t *testing.T) {
	const name = "rlark-baidu-gpu"
	for _, receipt := range []string{"original", ""} {
		t.Run("receipt="+receipt, func(t *testing.T) {
			p := &rlarkv1alpha1.ClusterProvision{
				ObjectMeta: metav1.ObjectMeta{Name: name, UID: "attempt", Annotations: map[string]string{provisionClusterReceipt: receipt}},
				Status:     rlarkv1alpha1.ClusterProvisionStatus{StagedRunStatus: rlarkv1alpha1.StagedRunStatus{Phase: rlarkv1alpha1.ClusterProvisionFailed}},
			}
			// Even copied ownership annotations cannot turn a replacement into the original.
			cluster := &rlarkv1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: name, UID: "replacement", Annotations: map[string]string{ownership.ProvisionUID: "attempt"}}}
			g := provisionGateway(t, provisionTestNetwork(), p, cluster)
			code, out := provisionCall(t, g, http.MethodPost, "/cluster-provisions/"+name+"/clear", name, `{"machine_gone":true}`)
			if code != http.StatusConflict {
				t.Fatalf("clear=%d %v", code, out)
			}
			for _, action := range g.kubeClient.(*clientset.Clientset).Actions() {
				if action.GetVerb() == "delete" {
					t.Fatalf("cleanup attempted a delete: %v", action)
				}
			}
		})
	}
}

func TestClearClusterKeepsReplacementCredentialAfterOriginalClusterIsGone(t *testing.T) {
	const name = "rlark-baidu-gpu"
	p := &rlarkv1alpha1.ClusterProvision{ObjectMeta: metav1.ObjectMeta{Name: name, UID: "attempt", Annotations: map[string]string{provisionClusterReceipt: "original"}}}
	g := provisionGateway(t, provisionTestNetwork(), p)
	ctx := context.Background()
	secrets := g.rawClient.CoreV1().Secrets(stationmember.CredentialNamespace)
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
		Name: memberclient.SecretName(name), Namespace: stationmember.CredentialNamespace, UID: "old-secret",
		Annotations: map[string]string{ownership.ProvisionUID: "attempt"},
	}}
	if _, err := secrets.Create(ctx, secret, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := ownership.WriteCredential(ctx, secrets, secret, "attempt"); err != nil {
		t.Fatal(err)
	}
	claimed, err := secrets.Get(ctx, secret.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := secrets.Delete(ctx, secret.Name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	claimed.UID = "replacement-secret"
	if _, err := secrets.Create(ctx, claimed, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	code, out := provisionCall(t, g, http.MethodPost, "/cluster-provisions/"+name+"/clear", name, `{"machine_gone":true}`)
	if code != http.StatusOK {
		t.Fatalf("clear=%d %v", code, out)
	}
	if current, err := secrets.Get(ctx, secret.Name, metav1.GetOptions{}); err != nil || current.UID != "replacement-secret" {
		t.Fatalf("replacement credential changed: %v, %v", current, err)
	}
}

func TestClearClusterSendsOriginalUIDAsDeletePrecondition(t *testing.T) {
	const name = "rlark-baidu-gpu"
	p := &rlarkv1alpha1.ClusterProvision{ObjectMeta: metav1.ObjectMeta{Name: name, UID: "attempt",
		Annotations: map[string]string{provisionClusterReceipt: "original"}}}
	cluster := &rlarkv1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: name, UID: "original",
		Annotations: map[string]string{ownership.ProvisionUID: "attempt"}}}
	g := provisionGateway(t, provisionTestNetwork(), p, cluster)
	kube := g.kubeClient.(*clientset.Clientset)
	attempted := false
	kube.PrependReactor("delete", "clusters", func(action ktesting.Action) (bool, runtime.Object, error) {
		attempted = true
		options := action.(ktesting.DeleteAction).GetDeleteOptions()
		if options.Preconditions == nil || options.Preconditions.UID == nil || *options.Preconditions.UID != "original" {
			t.Fatalf("unfenced delete: %#v", options)
		}
		return true, nil, apierrors.NewConflict(rlarkv1alpha1.Resource("clusters"), name, fmt.Errorf("UID precondition failed after replacement"))
	})
	code, out := provisionCall(t, g, http.MethodPost, "/cluster-provisions/"+name+"/clear", name, `{"machine_gone":true}`)
	if !attempted || code != http.StatusConflict {
		t.Fatalf("clear = %d %v, delete attempted = %v", code, out, attempted)
	}
	if _, err := kube.RlinfV1alpha1().ClusterProvisions().Get(context.Background(), name, metav1.GetOptions{}); err != nil {
		t.Fatalf("provision record must remain on UID conflict: %v", err)
	}
}

func TestReserveProvisionClusterPersistsOriginalUIDBeforeAgentRegistration(t *testing.T) {
	const name = "rlark-baidu-gpu"
	ctx := context.Background()
	p := &rlarkv1alpha1.ClusterProvision{ObjectMeta: metav1.ObjectMeta{Name: name, UID: "attempt"}}
	g := provisionGateway(t, provisionTestNetwork(), p)
	g.kubeClient.(*clientset.Clientset).PrependReactor("create", "clusters", func(action ktesting.Action) (bool, runtime.Object, error) {
		cluster := action.(ktesting.CreateAction).GetObject().(*rlarkv1alpha1.Cluster)
		cluster.UID = "assigned-cluster"
		return false, nil, nil
	})
	if err := g.reserveProvisionCluster(ctx, p); err != nil || p.Annotations[provisionClusterReceipt] != "assigned-cluster" {
		t.Fatalf("reserve = %v, %v", p.Annotations, err)
	}
	written, err := g.kubeClient.RlinfV1alpha1().ClusterProvisions().Get(ctx, name, metav1.GetOptions{})
	if err != nil || written.Annotations[provisionClusterReceipt] != "assigned-cluster" {
		t.Fatalf("missing original UID receipt: %v, %v", written, err)
	}
	if err := g.reserveProvisionCluster(ctx, written); err != nil || written.Annotations[provisionClusterReceipt] != "assigned-cluster" {
		t.Fatalf("retry changed the binding: %v, %v", written.Annotations, err)
	}
}

func TestHostRollbackRejectsReplacementOrMissingNativeClusterUID(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "provision")
	if err := os.WriteFile(marker+".cluster", []byte("native-original\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, uid := range []string{"native-original", "native-replacement", ""} {
		t.Run("uid="+uid, func(t *testing.T) {
			// Run the exact rollback guard with just the Kubernetes read substituted.
			script := provisionHostScript("making", "marker="+sshlogin.Quote(marker)+"\nnative_cluster_uid() { printf '%s' "+
				sshlogin.Quote(uid)+"; }\nverify_host_cluster\necho permitted")
			out, err := exec.Command("sh", "-c", script).CombinedOutput()
			if uid == "native-original" {
				if err != nil || strings.TrimSpace(string(out)) != "permitted" {
					t.Fatalf("original UID rejected: %s %v", out, err)
				}
			} else if err == nil || strings.Contains(string(out), "permitted") {
				t.Fatalf("guard accepted %q: %s %v", uid, out, err)
			}
		})
	}
}

func TestPartialProvisionRollbackRequiresOriginalInstallJournal(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "marker")
	journal := filepath.Join(dir, "journal")
	admin := filepath.Join(dir, "admin.conf")
	if err := os.Mkdir(journal, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(admin, nil, 0600); err != nil {
		t.Fatal(err)
	}
	script := strings.NewReplacer(
		"/var/lib/rlark/control-plane", journal,
		"/etc/kubernetes/admin.conf", admin,
	).Replace(provisionHostScript("original", "marker="+sshlogin.Quote(marker)+"\nverify_host_cluster"))
	for _, owner := range []string{"", "replacement", "original"} {
		t.Run(owner, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(journal, "provision-uid"), []byte(owner), 0600); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command("sh", "-c", script).CombinedOutput()
			if (err == nil) != (owner == "original") {
				t.Fatalf("unexpected guard result for %q: %s %v", owner, out, err)
			}
		})
	}
}

// The installer's directory names the making before the installer starts, and the UID of a cluster it completed is
// recorded also when it then fails: the clear takes the control plane for the making's own by them.
func TestTheInstallerIsBoundToItsMakingAlsoWhenItFails(t *testing.T) {
	g := provisionGateway(t, provisionTestNetwork(map[string]interface{}{"clusterID": "rlark-baidu-gpu", "nodeName": "gpu-1", "config": boxDocument}))
	g.stationBootstrap = &fakeStationBootstrap{}
	var ran []string
	box := &joinBox{answer: func(script string) (string, error) {
		if strings.Contains(script, "\n./station-bootstrap control-plane 2>&1\n") {
			ran = append(ran, "installer")
			return "", errors.New("the manifests were not applied")
		}
		if strings.Contains(script, "--status") {
			return "status={}\nreached=yes\n", nil
		}
		lines := strings.Split(strings.TrimSpace(script), "\n")
		ran = append(ran, lines[len(lines)-1])
		return "", nil
	}}
	p := &rlarkv1alpha1.ClusterProvision{ObjectMeta: metav1.ObjectMeta{Name: "rlark-baidu-gpu", UID: "making"},
		Spec:   rlarkv1alpha1.ClusterProvisionSpec{Machine: &rlarkv1alpha1.ClusterProvisionMachine{SSHMachine: rlarkv1alpha1.SSHMachine{Address: "1.2.3.4"}, TunnelEndpoint: "1.2.3.4:51820"}},
		Status: rlarkv1alpha1.ClusterProvisionStatus{Facts: rlarkv1alpha1.ClusterProvisionFacts{NodeName: "gpu-1", TunnelAddress: "10.254.240.6"}}}
	_, err := testProvisionRun(g, box, p).controlPlane(t.Context())
	if err == nil || !strings.Contains(err.Error(), "the manifests were not applied") {
		t.Fatalf("err = %v", err)
	}
	if want := []string{"claim_host", "start_tunnel", "bind_installer", "installer", "record_host_cluster"}; !slices.Equal(ran, want) {
		t.Fatalf("ran %q, want %q", ran, want)
	}
}

func TestClearKeepsProvisionWhenSiteNetworkReceiptLacksPersistedFacts(t *testing.T) {
	const name = "rlark-baidu-gpu"
	network := provisionTestNetwork()
	network.SetUID("site-network")
	network.SetAnnotations(map[string]string{siteProvisionAnnotation(name): siteProvisionReceipt("attempt", "site-network", "cp."+name+".rlark.internal", "cp-1", "10.254.240.8", "key", "baidu")})
	p := &rlarkv1alpha1.ClusterProvision{
		ObjectMeta: metav1.ObjectMeta{Name: name, UID: "attempt", Annotations: map[string]string{provisionClusterReceipt: "original"}},
		Spec:       rlarkv1alpha1.ClusterProvisionSpec{Site: "baidu"},
	}
	g := provisionGateway(t, network, p)
	code, out := provisionCall(t, g, http.MethodPost, "/cluster-provisions/"+name+"/clear", name, `{"machine_gone":true}`)
	if code != http.StatusConflict {
		t.Fatalf("clear=%d %v", code, out)
	}
	if _, err := g.kubeClient.RlinfV1alpha1().ClusterProvisions().Get(t.Context(), name, metav1.GetOptions{}); err != nil {
		t.Fatalf("lost provisioning record: %v", err)
	}
}

func TestClearSucceedsWhenSiteNetworkIsAbsent(t *testing.T) {
	const name = "rlark-baidu-gpu"
	p := &rlarkv1alpha1.ClusterProvision{
		ObjectMeta: metav1.ObjectMeta{Name: name, UID: "attempt", Annotations: map[string]string{provisionClusterReceipt: "original"}},
		Spec:       rlarkv1alpha1.ClusterProvisionSpec{Site: "baidu"},
	}
	cluster := &rlarkv1alpha1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: name, UID: "original", Annotations: map[string]string{ownership.ProvisionUID: "attempt"}},
	}
	g := provisionGateway(t, provisionTestNetwork(), p, cluster)
	if err := g.stationClient.Resource(stationidentity.SiteNetworkGVR).Namespace(identity.StationNamespace).Delete(t.Context(), "default", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	code, out := provisionCall(t, g, http.MethodPost, "/cluster-provisions/"+name+"/clear", name, `{"machine_gone":true}`)
	if code != http.StatusOK {
		t.Fatalf("clear=%d %v", code, out)
	}
	if _, err := g.kubeClient.RlinfV1alpha1().Clusters().Get(t.Context(), name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("cluster should be deleted: %v", err)
	}
	if _, err := g.kubeClient.RlinfV1alpha1().ClusterProvisions().Get(t.Context(), name, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("provision should be deleted: %v", err)
	}
}

// A Pod's hostname is its own name, so the check of a node without GPUs reads the node from the downward API.
func TestTheCheckJobOfANodeWithoutGPUsPrintsItsNode(t *testing.T) {
	job, want := checkJob("check-x", "ubuntu", rlarkv1alpha1.ClusterProvisionFacts{NodeName: "baidu"})
	container := job.Spec.Tasks[0].Workload.Template.Spec.Containers[0]
	if want != "node=baidu" || len(container.Env) != 1 || container.Env[0].ValueFrom.FieldRef.FieldPath != "spec.nodeName" ||
		!strings.Contains(string(job.Spec.Tasks[0].Workload.Parameters.Raw), "echo node=$NODE_NAME") {
		t.Fatalf("want %q, env %+v, run %s", want, container.Env, job.Spec.Tasks[0].Workload.Parameters.Raw)
	}
}
