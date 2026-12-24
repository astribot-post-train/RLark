package stationapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// reportingHub is an enrolled hub whose latest report names the peers given.
func reportingHub(namespace, name, key string, reportedAt time.Time, peers ...map[string]interface{}) *unstructured.Unstructured {
	listed := make([]interface{}, len(peers))
	for i, peer := range peers {
		listed[i] = peer
	}
	hub := documentHolder("NetworkEnrollment", namespace, name, "Enrolled", key, "{}")
	_ = unstructured.SetNestedField(hub.Object, map[string]interface{}{"reportedAt": reportedAt.UTC().Format(time.RFC3339Nano), "wireguard": map[string]interface{}{"interface": "st-wg0", "peers": listed}}, "status", "observation")
	return hub
}

// A node that redeemed its code asks, with its own key, how far its key has reached the peers it dials: the peers'
// reports name it once their tunnels hold its key; the state it sends back keeps when each peer was first seen with it.
func TestPropagationAnswersThePeersReportsOfTheNode(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	node := newDocumentNode(t)
	hub, other := newDocumentNode(t).public(), newDocumentNode(t).public()
	document := `{"interface":"st-wg0","peers":[{"publicKey":"` + hub + `","endpoint":"1.2.3.4:51820","keepaliveSeconds":25},{"publicKey":"` + other + `","endpoint":"1.2.3.5:51820"},{"publicKey":"` + newDocumentNode(t).public() + `"}]}`
	api, client := testNetworkDocuments(t, &now,
		documentHolder("NodeAdmission", "baidu", "gpu-2", "", node.public(), document),
		reportingHub("ksyun", "10-0-2-57", hub, now.Add(-10*time.Second), map[string]interface{}{"name": "baidu/gpu-2", "latestHandshake": now.Add(-time.Second).UTC().Format(time.RFC3339Nano)}),
		reportingHub("office", "desk", other, now),
	)
	ask := func(body map[string]any) (int, map[string]any) {
		t.Helper()
		body["public_key"] = node.public()
		data, _ := json.Marshal(body)
		response := apiRequest(api, http.MethodPost, "/v1/network/propagation", string(data), "")
		var answer map[string]any
		_ = json.Unmarshal(response.Body.Bytes(), &answer)
		if response.Code == http.StatusUnauthorized {
			body["challenge"] = answer["challenge"]
			body["proof"] = node.prove(documentAnswer{Challenge: answer["challenge"].(string), ServerKey: answer["server_key"].(string)})
			data, _ = json.Marshal(body)
			response = apiRequest(api, http.MethodPost, "/v1/network/propagation", string(data), "")
			answer = nil
			_ = json.Unmarshal(response.Body.Bytes(), &answer)
		}
		return response.Code, answer
	}
	status, answer := ask(map[string]any{})
	if status != http.StatusOK || answer["failure"] != nil || !strings.Contains(answer["message"].(string), "peer 拿到密钥 1/2（等 office/desk）") {
		t.Fatalf("%d %v", status, answer)
	}
	peers := answer["peers"].([]any)
	if len(peers) != 2 || peers[0].(map[string]any)["name"] != "ksyun/10-0-2-57" || peers[0].(map[string]any)["hasKey"] != true || peers[1].(map[string]any)["hasKey"] != false {
		t.Fatalf("peers %v", peers)
	}
	// Past the window, a peer whose fresh report still lacks the key is named.
	state := answer["state"].(map[string]any)
	now = now.Add(nodeapi.KeyWindow + time.Second)
	if status, answer = ask(map[string]any{"state": state}); status != http.StatusOK || !strings.Contains(answer["failure"].(string), "office/desk 在") {
		t.Fatalf("%d %v", status, answer)
	}
	// Every peer has the key and none answers: the operator is told which addresses the machine dials.
	for _, peer := range []*unstructured.Unstructured{
		reportingHub("ksyun", "10-0-2-57", hub, now, map[string]interface{}{"name": "baidu/gpu-2"}),
		reportingHub("office", "desk", other, now, map[string]interface{}{"name": "baidu/gpu-2"}),
	} {
		if _, err := client.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(peer.GetNamespace()).Update(context.Background(), peer, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	keyed := map[string]any{"since": state["since"], "keyed": map[string]any{"ksyun/10-0-2-57": state["since"], "office/desk": state["since"]}}
	if status, answer = ask(map[string]any{"state": keyed}); status != http.StatusOK || answer["failure"] == nil || !strings.Contains(answer["failure"].(string), "UDP 1.2.3.4:51820, 1.2.3.5:51820 ") {
		t.Fatalf("%d %v", status, answer)
	}
}
