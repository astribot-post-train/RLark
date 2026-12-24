package gateway

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	api "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/jobsecret"
	"github.com/rlinf/rlark/apps/rlark/astribot/robotssh"
	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	"github.com/rlinf/rlark/apps/rlark/pkg/configs"
	stationjobsecret "github.com/rlinf/rlark/astribot/station/jobsecret"
)

func TestPeoplesKeysGoToEveryClusterAndTheNodesKeysComeBackAsSSHConfigAndKnownHosts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	node := func(name string, labels, annotations map[string]string) *api.Node {
		return &api.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "robots", Labels: labels, Annotations: annotations},
			Status: api.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "10.254.240.31"}}}}
	}
	robot := map[string]string{"rlark.io/robot-model": "s1u"}
	people := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: common.SSHUserKeySecretName, Namespace: "management"},
		Data: map[string][]byte{"alexfu": []byte("ssh-ed25519 AAAA alexfu@ws"), "5090": []byte("ssh-ed25519 BBBB server@5090")}}
	g := &Gateway{config: Config{KubeClientConfig: configs.KubernetesClientConfig{Namespace: "management"}}, rawClient: fake.NewSimpleClientset(people),
		kubeClient: clientset.NewSimpleClientset(
			node("s1u-083", robot, map[string]string{
				robotssh.X86Annotation:  `{"account": "astribot", "host": ["ssh-ed25519 X86HOST"], "clients": ["ssh-ed25519 X86CLIENT"]}`,
				robotssh.OrinAnnotation: `{"account": "astribot", "address": "192.168.0.11", "host": ["ssh-ed25519 ORINHOST"], "clients": []}`,
				robotssh.VRAnnotation:   `{"state": "unauthorized", "headsets": [{"serial": "3487C10J6Q08WG", "name": "Quest 3S", "usb": "unauthorized"}], "keys": []}`}),
			node("s1u-340", robot, nil), // has published nothing yet
			node("gpu-01", nil, map[string]string{robotssh.X86Annotation: `{"account": "root", "host": ["ssh-ed25519 GPUHOST"], "clients": []}`}),
			node("gpu-03", nil, map[string]string{robotssh.X86Annotation: `{"account": "", "host": ["ssh-ed25519 GPU3HOST"], "clients": []}`}), // nobody can log in to it
			node("gpu-02", nil, nil), // not a robot and has published nothing: not listed
		),
		astribotState: astribotState{stationClient: stationHandlerClient(stationHandlerCluster("robots", "robots"), stationHandlerCluster("gpus", "gpus"))}}
	get := func(format string) string {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest("GET", "/api/v1/robot-ssh?format="+format, nil)
		g.handleRobotSSH(c)
		if recorder.Code != 200 {
			t.Fatalf("%s: %d %s", format, recorder.Code, recorder.Body.String())
		}
		return recorder.Body.String()
	}

	var listed struct{ Items []robotssh.Node }
	if err := json.Unmarshal([]byte(get("json")), &listed); err != nil || len(listed.Items) != 4 || listed.Items[0].X86.Account != "root" || listed.Items[0].Orin != nil ||
		listed.Items[2].Orin.Host[0] != "ssh-ed25519 ORINHOST" || listed.Items[3].X86 != nil ||
		!strings.Contains(string(listed.Items[2].VR), `"Quest 3S"`) || string(listed.Items[3].VR) != "null" {
		t.Fatalf("robots: %+v %v", listed, err)
	}
	if config := get("ssh_config"); config != "Host gpu-01\n  HostName 10.254.240.31\n  User root\n  HostKeyAlias gpu-01\n\n"+
		"Host s1u-083\n  HostName 10.254.240.31\n  User astribot\n  HostKeyAlias s1u-083\n\n"+
		"Host s1u-083-orin\n  HostName 192.168.0.11\n  User astribot\n  ProxyJump s1u-083\n  HostKeyAlias s1u-083-orin\n\n" {
		t.Fatalf("ssh_config:\n%s", config)
	}
	if known := get("known_hosts"); known != "gpu-01 ssh-ed25519 GPUHOST\ngpu-03 ssh-ed25519 GPU3HOST\ns1u-083 ssh-ed25519 X86HOST\ns1u-083-orin ssh-ed25519 ORINHOST\n" {
		t.Fatalf("known_hosts:\n%s", known)
	}

	// Reading the nodes delivered people's keys to every cluster, each line named by its owner.
	delivered := func() jobsecret.Secret {
		declaration, err := g.rawClient.CoreV1().Secrets("management").Get(ctx, stationjobsecret.DeclarationName(robotssh.SecretName), metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		stored, err := jobsecret.Read(declaration)
		if err != nil {
			t.Fatal(err)
		}
		return stored
	}
	if stored := delivered(); strings.Join(stored.Clusters, ",") != "gpus,robots" || stored.Data[robotssh.SecretKey] !=
		"ssh-ed25519 AAAA rlark-operator:alexfu\nssh-ed25519 BBBB rlark-operator:5090" {
		t.Fatalf("delivered: %+v", stored)
	}
	// A key taken off the page goes from the nodes with the next delivery.
	delete(people.Data, "5090")
	if _, err := g.rawClient.CoreV1().Secrets("management").Update(ctx, people, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	g.deliverSSHKeysToRobots(ctx)
	if stored := delivered(); stored.Data[robotssh.SecretKey] != "ssh-ed25519 AAAA rlark-operator:alexfu" {
		t.Fatalf("after a removal: %+v", stored)
	}
}
