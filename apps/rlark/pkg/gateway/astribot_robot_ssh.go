package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// The machines people work from and the nodes know each other's ssh keys through RLark. A key on the SSH key page
// (rlark-ssh-keys) is also the right to log in to every node: the job secret robot-ssh-keys holds those keys as one
// authorized_keys file, delivered to every cluster, where the Addon s1u-robot puts them on each robot's x86 and Orin
// and the Addon node-ssh-keys on every other node. Each node publishes its own keys, host and client, on its Node;
// GET /robot-ssh gathers them as JSON, as an ssh_config that names every node and Orin, or as the known_hosts that
// trusts them.
const (
	robotSSHKeysSecret = "robot-ssh-keys"
	robotSSHKeysKey    = "authorized_keys"
	// What the administrator reads of it on the secrets page.
	robotSSHKeysDescription = "运维人员的 SSH 公钥（SSH 公钥页），s1u-robot 放到每台机器人的 x86 和 Orin 上，node-ssh-keys 放到别的节点上；由网关维护，不要手改"
	robotSSHKeyComment      = "rlark-operator:" // the robots know the lines they placed by it
	x86SSHKeysAnnotation    = "rlark.io/ssh-keys"
	orinSSHKeysAnnotation   = "rlark.io/orin-ssh-keys"
	vrAnnotation            = "rlark.io/vr" // the VR headsets on the robot's Orin and the adb keys they are asked to trust
)

// robotSSHKeys is what one computer of a node publishes: the account to log in as, its address on the way there,
// its host keys and the public keys of its accounts' own keys.
type robotSSHKeys struct {
	Account string   `json:"account"`
	Address string   `json:"address,omitempty"`
	Host    []string `json:"host"`
	Clients []string `json:"clients"`
}

type robotSSH struct {
	Name        string        `json:"name"`
	Namespace   string        `json:"namespace"`
	DisplayName string        `json:"displayName,omitempty"`
	Address     string        `json:"address"`
	X86         *robotSSHKeys `json:"x86"`
	Orin        *robotSSHKeys `json:"orin"`
	// VR is what the robot's Orin publishes of its VR headsets (s1u-robot's orin container): state, headsets
	// (serial, name, usb, browser, devtools) and keys (role, public, fingerprint); null before it has.
	VR json.RawMessage `json:"vr"`
}

// sshNodes are the Nodes in every cluster that are robots or have published their keys, by name.
func (g *Gateway) sshNodes(ctx context.Context) ([]robotSSH, error) {
	nodes, err := g.kubeClient.RlinfV1alpha1().Nodes("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	robots := make([]robotSSH, 0, len(nodes.Items))
	for _, node := range nodes.Items {
		if _, robot := node.Labels[stationv1alpha1.RobotModelLabel]; !robot && node.Annotations[x86SSHKeysAnnotation] == "" {
			continue
		}
		robot := robotSSH{Name: node.Name, Namespace: node.Namespace, DisplayName: node.Spec.DisplayName}
		for _, address := range node.Status.Addresses {
			if address.Type == corev1.NodeInternalIP {
				robot.Address = address.Address
			}
		}
		robot.X86 = publishedSSHKeys(node.Annotations[x86SSHKeysAnnotation])
		robot.Orin = publishedSSHKeys(node.Annotations[orinSSHKeysAnnotation])
		if vr := node.Annotations[vrAnnotation]; json.Valid([]byte(vr)) {
			robot.VR = json.RawMessage(vr)
		}
		robots = append(robots, robot)
	}
	sort.Slice(robots, func(i, j int) bool { return robots[i].Name < robots[j].Name })
	return robots, nil
}

// publishedSSHKeys is what a robot's computer published, or nil before it has (or what it wrote cannot be read).
func publishedSSHKeys(raw string) *robotSSHKeys {
	var keys robotSSHKeys
	if json.Unmarshal([]byte(raw), &keys) != nil {
		return nil
	}
	return &keys
}

// handleRobotSSH answers GET /robot-ssh: every node's keys (format=json, the default), an ssh_config with a Host
// <node> for it (a robot's x86) and <node>-orin for a robot's Orin through the x86, or the known_hosts lines for both.
func (g *Gateway) handleRobotSSH(c *gin.Context) {
	robots, err := g.sshNodes(c.Request.Context())
	if err != nil {
		respondKubeError(c, fmt.Sprintf("list nodes: %v", err), err)
		return
	}
	// A cluster that joined since the keys last changed gets them now.
	g.deliverSSHKeysToRobots(c.Request.Context())
	switch c.DefaultQuery("format", "json") {
	case "json":
		c.JSON(http.StatusOK, gin.H{"items": robots})
	case "ssh_config":
		c.String(http.StatusOK, "%s", sshConfigOf(robots))
	case "known_hosts":
		c.String(http.StatusOK, "%s", knownHostsOf(robots))
	default:
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "format is json, ssh_config or known_hosts")
	}
}

func sshConfigOf(robots []robotSSH) string {
	var text strings.Builder
	for _, robot := range robots {
		// ssh refuses a whole file over one User without a name: a node with no account to log in as is left out.
		if robot.X86 == nil || robot.X86.Account == "" || robot.Address == "" {
			continue
		}
		fmt.Fprintf(&text, "Host %s\n  HostName %s\n  User %s\n  HostKeyAlias %s\n\n", robot.Name, robot.Address, robot.X86.Account, robot.Name)
		if robot.Orin != nil {
			fmt.Fprintf(&text, "Host %s-orin\n  HostName %s\n  User %s\n  ProxyJump %s\n  HostKeyAlias %s-orin\n\n",
				robot.Name, robot.Orin.Address, robot.Orin.Account, robot.Name, robot.Name)
		}
	}
	return text.String()
}

// knownHostsOf names the computers by the aliases sshConfigOf gives them: every Orin has the same address on its
// robot's own network.
func knownHostsOf(robots []robotSSH) string {
	var text strings.Builder
	trust := func(alias string, computer *robotSSHKeys) {
		if computer == nil {
			return
		}
		for _, key := range computer.Host {
			fmt.Fprintf(&text, "%s %s\n", alias, key)
		}
	}
	for _, robot := range robots {
		trust(robot.Name, robot.X86)
		trust(robot.Name+"-orin", robot.Orin)
	}
	return text.String()
}

// operatorAuthorizedKeys is every key of the SSH key page as an authorized_keys file, each line's comment naming
// whose it is.
func operatorAuthorizedKeys(secret *corev1.Secret) string {
	var lines []string
	for user, keys := range parseSSHKeysFromSecret(secret) {
		for _, key := range keys {
			if fields := strings.Fields(key); len(fields) >= 2 {
				lines = append(lines, fields[0]+" "+fields[1]+" "+robotSSHKeyComment+user)
			}
		}
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// deliverSSHKeysToRobots follows a change of the SSH key page. The change stands where the nodes cannot be given
// it now: the next read of the nodes' keys delivers it.
func (g *Gateway) deliverSSHKeysToRobots(ctx context.Context) {
	if err := g.syncRobotSSHKeys(ctx); err != nil {
		log.FromContext(ctx).Error(err, "Cannot deliver the operators' ssh keys to the nodes")
	}
}

// syncRobotSSHKeys makes the job secret robot-ssh-keys hold the SSH key page's keys, for every cluster. It is called
// after every change of the keys and whenever the nodes' keys are read.
func (g *Gateway) syncRobotSSHKeys(ctx context.Context) error {
	secret, err := g.getSSHKeySecret(ctx)
	if err != nil {
		return err
	}
	if secret == nil {
		secret = &corev1.Secret{}
	}
	clusters, err := g.kubeClient.RlinfV1alpha1().Clusters().List(ctx, metav1.ListOptions{})
	if err != nil || len(clusters.Items) == 0 {
		return err
	}
	want := jobSecretRequest{
		Name:        robotSSHKeysSecret,
		Description: robotSSHKeysDescription,
		Data:        map[string]string{robotSSHKeysKey: operatorAuthorizedKeys(secret)},
	}
	for _, cluster := range clusters.Items {
		want.Clusters = append(want.Clusters, cluster.Name)
	}
	sort.Strings(want.Clusters)
	_, stored, err := g.storedJobSecretOf(ctx, robotSSHKeysSecret)
	if err == nil && stored.Data[robotSSHKeysKey] == want.Data[robotSSHKeysKey] && slices.Equal(stored.Clusters, want.Clusters) {
		return nil
	}
	return putJobSecret(ctx, g.rawClient, g.managementNamespace(), "rlark:ssh-keys", want, true)
}
