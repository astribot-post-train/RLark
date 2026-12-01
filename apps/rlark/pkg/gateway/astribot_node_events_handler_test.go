package gateway

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	rlarkiov1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

func TestNodeEventsTellAChangeOfANodeOfAClusterAsItHappens(t *testing.T) {
	gin.SetMode(gin.TestMode)
	client := clientset.NewSimpleClientset(&rlarkiov1alpha1.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster-a"}, Spec: rlarkiov1alpha1.ClusterSpec{AgentNamespace: "agent-cluster-a"}})
	g := &Gateway{kubeClient: client}
	router := gin.New()
	router.GET("/events", g.handleNodeEvents)
	server := httptest.NewServer(router)
	defer server.Close()
	response, err := http.Get(server.URL + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatal("the console's nginx would hold the lines back")
	}
	lines := make(chan string)
	go func() {
		for scanner := bufio.NewScanner(response.Body); scanner.Scan(); {
			lines <- scanner.Text()
		}
	}()
	nodes := client.RlinfV1alpha1()
	ctx := t.Context()
	robot := &rlarkiov1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "s1u-314", Namespace: "agent-cluster-a", UID: "u", Labels: map[string]string{"rlark.io/power-state": "ready"}}}
	if _, err := nodes.Nodes("agent-cluster-a").Create(ctx, robot, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	// A Node of no cluster is not the list's, nor the stream's.
	if _, err := nodes.Nodes("orphan").Create(ctx, &rlarkiov1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: "x", Namespace: "orphan"}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	// Its heartbeat alone is told to nobody.
	now := metav1.Now()
	robot.Status.LastHeartbeatTime = &now
	if _, err := nodes.Nodes("agent-cluster-a").Update(ctx, robot, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	robot.Labels["rlark.io/power-state"] = "estop"
	if _, err := nodes.Nodes("agent-cluster-a").Update(ctx, robot, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct{ kind, state string }{{"ADDED", "ready"}, {"MODIFIED", "estop"}} {
		select {
		case line := <-lines:
			var told struct {
				Type string
				Node rlarkiov1alpha1.Node
			}
			if err := json.Unmarshal([]byte(line), &told); err != nil {
				t.Fatal(err)
			}
			if told.Type != want.kind || told.Node.Name != "s1u-314" || told.Node.Labels["rlark.io/power-state"] != want.state {
				t.Fatalf("got %s, want %v", line, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%v is not told", want)
		}
	}
}
