package stationapi

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/keyindex"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationresource"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/fake"
)

func testCluster(name, namespace string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "rlinf.io/v1alpha1", "kind": "Cluster",
		"metadata": map[string]interface{}{"name": name},
		"spec":     map[string]interface{}{"agentNamespace": namespace},
	}}
}

// testObservationSink stores what the nodes of the client's Clusters report.
func testObservationSink(client dynamic.Interface, now func() time.Time) *KubernetesObservationSink {
	sink := &KubernetesObservationSink{
		Client: client, Now: now, Enrolled: keyindex.Enrolled(client),
		Admitted: keyindex.Admitted(client), Declared: keyindex.Declared(client),
	}
	sink.Enrolled.Now, sink.Admitted.Now, sink.Declared.Now = now, now, now
	return sink
}

func testDynamicClient(objects ...runtime.Object) *fake.FakeDynamicClient {
	return fake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		stationresource.RLarkClusterGVR:      "ClusterList",
		stationresource.NetworkEnrollmentGVR: "NetworkEnrollmentList",
		stationresource.NodeAdmissionGVR:     "NodeAdmissionList",
		stationresource.SiteNetworkGVR:       "SiteNetworkList",
	}, objects...)
}

// A node's first report makes its record; every report replaces the one
// before it in status.observation and touches nothing else of the record,
// whichever Node of the name sends it.
func TestKubernetesObservationSinkWritesOnlyTheObservationOfTheNodesRecord(t *testing.T) {
	client := testDynamicClient(testCluster("cluster-a", "agent-a"))
	receivedAt := time.Date(2026, 11, 11, 1, 2, 3, 4, time.FixedZone("test", 8*60*60))
	sink := testObservationSink(client, func() time.Time { return receivedAt })
	evidence := validEvidence()
	evidence.ClusterID = "cluster-a"
	evidence.NodeName = "node-a"
	evidence.NodeInfo.SystemUUID = "system-a"
	evidence.NodeLabels = map[string]string{"rlark.io/node-category": "robot", "rlark.io/robot-model": "s1u"}
	evidence.NodeInfo.Architecture, evidence.NodeInfo.OSImage, evidence.NodeInfo.KernelVersion = "amd64", "Ubuntu", "6.8"
	evidence.NodePressures = []string{"DiskPressure"}
	responseTime := int64(240)
	observation := stationidentity.Observation{
		BootTime:  &receivedAt,
		Wireguard: &nodeapi.WireguardObservation{Interface: "st-wg0", PublicKey: "key", Addresses: []string{"10.254.240.10/32"}},
		Probes:    []v1alpha1.StationProbe{{Target: "10.254.240.11", OK: true, ResponseMicros: &responseTime}},
		Gateway:   &nodeapi.GatewayProgram{DocumentLevel: 2, Digest: strings.Repeat("ab", 32)},
		Agent:     v1alpha1.AgentProgram{Digest: strings.Repeat("cd", 32)},
	}
	resource := client.Resource(stationresource.NetworkEnrollmentGVR).Namespace("agent-a")
	store := func(e stationidentity.Evidence, o stationidentity.Observation) map[string]interface{} {
		t.Helper()
		if err := sink.Store(context.Background(), e, o); err != nil {
			t.Fatal(err)
		}
		stored, err := resource.Get(context.Background(), "node-a", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return stored.Object
	}
	created := store(evidence, observation)
	if spec, _ := json.Marshal(created["spec"]); string(spec) != `{"clusterID":"cluster-a","nodeUID":"n","systemUUID":"system-a"}` {
		t.Fatalf("the record of a first report: %s", spec)
	}
	reported := created["status"].(map[string]interface{})["observation"].(map[string]interface{})
	if reported["reportedAt"] != receivedAt.UTC().Format(time.RFC3339) || reported["nodeUID"] != "n" || reported["wireguard"].(map[string]interface{})["interface"] != "st-wg0" {
		t.Fatalf("the report: %v", reported)
	}
	probes, _ := json.Marshal(reported["probes"])
	if string(probes) != `[{"ok":true,"responseUs":240,"target":"10.254.240.11"}]` {
		t.Fatalf("stored Station probe = %s", probes)
	}
	identity := reported["identity"].(map[string]interface{})
	hardware := reported["hardware"].(map[string]interface{})
	if identity["category"] != "Robot" || identity["model"] != "s1u" || identity["source"] != "node-labels" || identity["reportedAt"] != receivedAt.UTC().Format(time.RFC3339) ||
		hardware["architecture"] != "amd64" || hardware["osImage"] != "Ubuntu" || hardware["kernelVersion"] != "6.8" {
		t.Fatalf("authenticated identity/hardware observation: identity=%v hardware=%v", identity, hardware)
	}
	programs, _ := json.Marshal(map[string]any{"gateway": reported["gateway"], "agent": reported["agent"], "pressures": reported["pressures"]})
	if want := `{"agent":{"digest":"` + strings.Repeat("cd", 32) + `"},"gateway":{"digest":"` + strings.Repeat("ab", 32) + `","documentLevel":2},"pressures":["DiskPressure"]}`; string(programs) != want {
		t.Fatalf("programs and pressures = %s", programs)
	}

	// A tunnel that has lost its key and addresses is not stored with those of the report before.
	bare := stationidentity.Observation{Agent: observation.Agent, Wireguard: &nodeapi.WireguardObservation{Interface: "st-wg0"}}
	reported = store(evidence, bare)["status"].(map[string]interface{})["observation"].(map[string]interface{})
	if tunnel, _ := json.Marshal(reported["wireguard"]); string(tunnel) != `{"interface":"st-wg0"}` {
		t.Fatalf("the tunnel of the latest report: %s", tunnel)
	}

	// station-controller answers and judges; the node enrolls.
	answered, _ := resource.Get(context.Background(), "node-a", metav1.GetOptions{})
	_ = unstructured.SetNestedField(answered.Object, "Enrolled", "status", "phase")
	_ = unstructured.SetNestedField(answered.Object, "Bound", "status", "node", "state")
	_ = unstructured.SetNestedField(answered.Object, "key", "spec", "publicKey")
	if _, err := resource.Update(context.Background(), answered, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	// A gateway that stopped reconciling, of a Node under no pressure, reinstalled under the same name.
	evidence.NodeUID, evidence.NodePressures = "reinstalled", []string{}
	again := store(evidence, stationidentity.Observation{Agent: observation.Agent})
	spec, status := again["spec"].(map[string]interface{}), again["status"].(map[string]interface{})
	if spec["nodeUID"] != "n" || spec["publicKey"] != "key" || status["phase"] != "Enrolled" || status["node"].(map[string]interface{})["state"] != "Bound" {
		t.Fatalf("a report changed what is not its own: %v", again)
	}
	reported = status["observation"].(map[string]interface{})
	_, wireguard := reported["wireguard"]
	_, bootTime := reported["bootTime"]
	_, gateway := reported["gateway"]
	if pressures, found := reported["pressures"].([]interface{}); reported["nodeUID"] != "reinstalled" || wireguard || bootTime || gateway || !found || len(pressures) != 0 {
		t.Fatalf("the latest report kept what the one before it said, or its pressures are not an empty list: %v", reported)
	}
}

// The record's schema takes no identity without a category: one written for a model alone had the whole report refused.
func TestObservedNodeIdentityIsOfLabelsThatNameAMachineType(t *testing.T) {
	for _, test := range []struct {
		name            string
		labels          map[string]string
		category, model string
	}{
		{"a robot by its model", map[string]string{"rlark.io/robot-model": "s1u"}, "Robot", "s1u"},
		{"a robot by its category", map[string]string{"rlark.io/node-category": "robot"}, "Robot", ""},
		{"a server by its type", map[string]string{"station.rlark.io/machine-type": "server"}, "Server", ""},
		{"a server in a robot's category", map[string]string{"station.rlark.io/machine-type": "server", "rlark.io/node-category": "robot"}, "Server", ""},
		{"a server by its category", map[string]string{"rlark.io/node-category": "cloud"}, "Server", ""},
		{"no labels", nil, "", ""},
	} {
		identity := observedNodeIdentity(stationidentity.Evidence{NodeLabels: test.labels}, time.Now())
		if test.category == "" {
			if identity != nil {
				t.Errorf("%s: %v", test.name, identity)
			}
			continue
		}
		if string(identity.Category) != test.category || identity.Model != test.model {
			t.Errorf("%s: %v", test.name, identity)
		}
	}
}

func TestAgentNamespaceRequiresUniqueAuthoritativeScope(t *testing.T) {
	t.Run("resolves by cluster object name", func(t *testing.T) {
		client := testDynamicClient(testCluster("cluster-a", "agent-a"))
		namespace, err := agentNamespace(context.Background(), client, "cluster-a")
		if err != nil || namespace != "agent-a" {
			t.Fatalf("namespace=%q err=%v", namespace, err)
		}
	})
	t.Run("rejects duplicate namespace claim", func(t *testing.T) {
		client := testDynamicClient(testCluster("cluster-a", "agent-a"), testCluster("cluster-b", "agent-a"))
		if _, err := agentNamespace(context.Background(), client, "cluster-a"); err == nil {
			t.Fatal("accepted duplicate authoritative namespace")
		}
	})
	t.Run("rejects unknown cluster", func(t *testing.T) {
		client := testDynamicClient(testCluster("cluster-a", "agent-a"))
		if _, err := agentNamespace(context.Background(), client, "missing"); !errors.Is(err, stationidentity.ErrClusterNotRegistered) {
			t.Fatalf("unknown cluster error=%v", err)
		}
	})
}

// A peer is named by the member enrolled with its key, or, before it enrolls, by the admission it redeemed or the
// SiteNetwork's declaration of it: a hub that reports such a key has taken the new node's document.
func TestObservationPeersAreStoredUnderTheMemberEnrolledWithTheirKey(t *testing.T) {
	enrollment := func(namespace, cluster, name, phase, key string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "station.rlark.io/v1alpha1", "kind": "NetworkEnrollment",
			"metadata": map[string]interface{}{"namespace": namespace, "name": name},
			"spec":     map[string]interface{}{"clusterID": cluster},
			"status":   map[string]interface{}{"phase": phase, "publicKey": key},
		}}
	}
	leaf, moved, stranger := "bGVhZi1rZXktbGVhZi1rZXktbGVhZi1rZXktbGVhZi0=", "bW92ZWQta2V5LW1vdmVkLWtleS1tb3ZlZC1rZXktbW8=", "c3RyYW5nZXItc3RyYW5nZXItc3RyYW5nZXItc3RyYW4="
	redeemed, declared := "cmVkZWVtZWQtcmVkZWVtZWQtcmVkZWVtZWQtcmVkZWU=", "ZGVjbGFyZWQtZGVjbGFyZWQtZGVjbGFyZWQtZGVjbGE="
	client := testDynamicClient(
		testCluster("cluster-a", "agent-a"),
		enrollment("agent-robot", "robot-01", "s1u-01-x86", "Enrolled", leaf),
		// A machine that moved leaves a rejected enrollment with its key behind.
		enrollment("agent-old", "old", "desk", "Rejected", moved),
		enrollment("agent-new", "new", "desk", "Enrolled", moved),
		&unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "station.rlark.io/v1alpha1", "kind": "NodeAdmission",
			"metadata": map[string]interface{}{"namespace": "agent-baidu", "name": "gpu-2"},
			"spec":     map[string]interface{}{"clusterID": "baidu"},
			"status":   map[string]interface{}{"publicKey": redeemed, "config": "{}"},
		}},
		&unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "station.rlark.io/v1alpha1", "kind": "SiteNetwork",
			"metadata": map[string]interface{}{"namespace": "station-system", "name": "default"},
			"spec": map[string]interface{}{"nodes": []interface{}{
				map[string]interface{}{"clusterID": "baidu", "nodeName": "gpu-1", "publicKey": declared},
				map[string]interface{}{"clusterID": "baidu", "nodeName": "gpu-9"},
			}},
		}},
	)
	sink := testObservationSink(client, time.Now)
	e := validEvidence()
	e.ClusterID = "cluster-a"
	e.NodeName = "hub"
	store := func(wireguard string) []interface{} {
		t.Helper()
		if err := sink.Store(context.Background(), e, stationidentity.Observation{Wireguard: reportedWireguard(t, wireguard)}); err != nil {
			t.Fatal(err)
		}
		stored, err := client.Resource(stationresource.NetworkEnrollmentGVR).Namespace("agent-a").Get(context.Background(), "hub", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		peers, _, _ := unstructured.NestedSlice(stored.Object, "status", "observation", "wireguard", "peers")
		return peers
	}
	peers := store(`{"interface":"st-wg0","peers":[
		{"publicKey":"` + stranger + `","receivedBytes":7},
		{"publicKey":"` + leaf + `","latestHandshake":"2026-11-14T01:02:03Z","receivedBytes":148,"sentBytes":92},
		{"publicKey":"` + moved + `"},
		{"publicKey":"` + redeemed + `"},
		{"publicKey":"` + declared + `","latestHandshake":"2026-11-14T01:02:04Z"}]}`)
	want := []interface{}{
		map[string]interface{}{"name": "robot-01/s1u-01-x86", "latestHandshake": "2026-11-14T01:02:03Z", "receivedBytes": int64(148), "sentBytes": int64(92)},
		map[string]interface{}{"name": "new/desk"},
		map[string]interface{}{"name": "baidu/gpu-2"},
		map[string]interface{}{"name": "baidu/gpu-1", "latestHandshake": "2026-11-14T01:02:04Z"},
	}
	if got, _ := json.Marshal(peers); len(peers) != 4 || string(got) != string(mustJSON(t, want)) {
		t.Fatalf("peers = %s", got)
	}
	if peers := store(`{"interface":"st-wg0"}`); len(peers) != 0 {
		t.Fatalf("a report without peers kept %v", peers)
	}
}

// Reports arrive from every node every 30 s; the enrollments are listed for
// all of them together, and sooner only for a key that is new.
func TestObservationSinkListsEnrollmentsOncePerInterval(t *testing.T) {
	enrollment := func(name, key string) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]interface{}{
			"apiVersion": "station.rlark.io/v1alpha1", "kind": "NetworkEnrollment",
			"metadata": map[string]interface{}{"namespace": "agent-robot", "name": name},
			"spec":     map[string]interface{}{"clusterID": "robot-01"},
			"status":   map[string]interface{}{"phase": "Enrolled", "publicKey": key},
		}}
	}
	first, second := "bGVhZi1rZXktbGVhZi1rZXktbGVhZi1rZXktbGVhZi0=", "bW92ZWQta2V5LW1vdmVkLWtleS1tb3ZlZC1rZXktbW8="
	client := testDynamicClient(testCluster("cluster-a", "agent-a"), enrollment("first", first))
	clock := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	sink := testObservationSink(client, func() time.Time { return clock })
	e := validEvidence()
	e.ClusterID = "cluster-a"
	e.NodeName = "hub"
	// lists is how often the enrollments have been listed, names what is stored.
	report := func(after time.Duration, keys ...string) (lists int, names string) {
		t.Helper()
		clock = clock.Add(after)
		peers := make([]string, len(keys))
		for i, key := range keys {
			peers[i] = `{"publicKey":"` + key + `"}`
		}
		if err := sink.Store(context.Background(), e, stationidentity.Observation{Wireguard: reportedWireguard(t, `{"interface":"st-wg0","peers":[`+strings.Join(peers, ",")+`]}`)}); err != nil {
			t.Fatal(err)
		}
		for _, action := range client.Actions() {
			if action.Matches("list", "networkenrollments") {
				lists++
			}
		}
		stored, err := client.Resource(stationresource.NetworkEnrollmentGVR).Namespace("agent-a").Get(context.Background(), "hub", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		entries, _, _ := unstructured.NestedSlice(stored.Object, "status", "observation", "wireguard", "peers")
		for _, entry := range entries {
			names += entry.(map[string]interface{})["name"].(string) + " "
		}
		return lists, names
	}
	report(0, first)
	if lists, names := report(time.Second, first); lists != 1 || names != "robot-01/first " {
		t.Fatalf("first reports: %d lists, %q", lists, names)
	}
	if _, err := client.Resource(stationresource.NetworkEnrollmentGVR).Namespace("agent-robot").Create(context.Background(), enrollment("second", second), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if lists, names := report(time.Second, first, second); lists != 1 || names != "robot-01/first " {
		t.Fatalf("a new key within five seconds: %d lists, %q", lists, names)
	}
	if lists, names := report(4*time.Second, first, second); lists != 2 || names != "robot-01/first robot-01/second " {
		t.Fatalf("a new key after five seconds: %d lists, %q", lists, names)
	}
	// Enrolled peers are in neither the NodeAdmissions nor the SiteNetwork: they are no reason to read those again.
	others := func() (reads int) {
		for _, action := range client.Actions() {
			if action.Matches("list", "nodeadmissions") || action.Matches("get", "sitenetworks") {
				reads++
			}
		}
		return reads
	}
	before := others()
	if report(6*time.Second, first, second); others() != before {
		t.Fatalf("enrolled peers had the other indexes read again: %d reads, then %d", before, others())
	}
	if lists, _ := report(23*time.Second, first, second); lists != 2 {
		t.Fatalf("known keys within thirty seconds: %d lists", lists)
	}
	if lists, _ := report(2*time.Second, first, second); lists != 3 {
		t.Fatalf("after thirty seconds: %d lists", lists)
	}
}

func reportedWireguard(t *testing.T, report string) *nodeapi.WireguardObservation {
	t.Helper()
	var wireguard nodeapi.WireguardObservation
	if err := json.Unmarshal([]byte(report), &wireguard); err != nil {
		t.Fatal(err)
	}
	return &wireguard
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
