package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
)

// The machines people work from and the robots know each other's ssh keys through RLark. A key on the SSH key page
// (rlark-ssh-keys) is also the right to log in to every robot's x86 and Orin: the job secret robot-ssh-keys holds
// those keys as one authorized_keys file, delivered to every cluster that has robots, where the Addon s1u-robot puts
// them on each x86 and Orin. Each robot publishes its own keys, host and client, on its Node; GET /robot-ssh gathers
// them as JSON, as an ssh_config that names every x86 and Orin, or as the known_hosts that trusts them.
const (
	robotSSHKeysSecret    = "robot-ssh-keys"
	robotSSHKeysKey       = "authorized_keys"
	robotSSHKeyComment    = "rlark-operator:" // the robots know the lines they placed by it
	x86SSHKeysAnnotation  = "rlark.io/ssh-keys"
	orinSSHKeysAnnotation = "rlark.io/orin-ssh-keys"
	vrAnnotation          = "rlark.io/vr" // the VR headsets on the robot's Orin and the adb keys they are asked to trust
)

// robotSSHKeys is what one computer of a robot publishes: the account to log in as, its address on the way there,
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

// robotSSHNodes are the robots' Nodes in every cluster, by name.
func (g *Gateway) robotSSHNodes(ctx context.Context) ([]robotSSH, error) {
	nodes, err := g.kubeClient.RlinfV1alpha1().Nodes("").List(ctx, metav1.ListOptions{LabelSelector: "rlark.io/robot-model"})
	if err != nil {
		return nil, err
	}
	robots := make([]robotSSH, 0, len(nodes.Items))
	for _, node := range nodes.Items {
		robot := robotSSH{Name: node.Name, Namespace: node.Namespace, DisplayName: node.Spec.DisplayName}
		for _, address := range node.Status.Addresses {
			if address.Type == corev1.NodeInternalIP {
				robot.Address = address.Address
			}
		}
		robot.X86, robot.Orin = publishedSSHKeys(node.Annotations[x86SSHKeysAnnotation]), publishedSSHKeys(node.Annotations[orinSSHKeysAnnotation])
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

// handleRobotSSH answers GET /robot-ssh: every robot's keys (format=json, the default), an ssh_config with a Host
// <node> for its x86 and <node>-orin for its Orin through the x86, or the known_hosts lines for both.
func (g *Gateway) handleRobotSSH(c *gin.Context) {
	robots, err := g.robotSSHNodes(c.Request.Context())
	if err != nil {
		respondKubeError(c, fmt.Sprintf("list robots: %v", err), err)
		return
	}
	// A cluster with robots that joined since the keys last changed gets them now.
	g.deliverSSHKeysToRobots(c.Request.Context())
	var text strings.Builder
	switch c.DefaultQuery("format", "json") {
	case "json":
		c.JSON(http.StatusOK, gin.H{"items": robots})
		return
	case "ssh_config":
		for _, robot := range robots {
			if robot.X86 == nil || robot.Address == "" {
				continue
			}
			fmt.Fprintf(&text, "Host %s\n  HostName %s\n  User %s\n  HostKeyAlias %s\n\n", robot.Name, robot.Address, robot.X86.Account, robot.Name)
			if robot.Orin != nil {
				fmt.Fprintf(&text, "Host %s-orin\n  HostName %s\n  User %s\n  ProxyJump %s\n  HostKeyAlias %s-orin\n\n",
					robot.Name, robot.Orin.Address, robot.Orin.Account, robot.Name, robot.Name)
			}
		}
	case "known_hosts":
		// By the aliases the ssh_config names them by: every Orin has the same address on its robot's own network.
		for _, robot := range robots {
			for _, computer := range []struct {
				alias string
				keys  *robotSSHKeys
			}{{robot.Name, robot.X86}, {robot.Name + "-orin", robot.Orin}} {
				if computer.keys == nil {
					continue
				}
				for _, key := range computer.keys.Host {
					fmt.Fprintf(&text, "%s %s\n", computer.alias, key)
				}
			}
		}
	default:
		respondError(c, http.StatusBadRequest, CodeInvalidQueryParameter, "format is json, ssh_config or known_hosts")
		return
	}
	c.String(http.StatusOK, text.String())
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

// deliverSSHKeysToRobots follows a change of the SSH key page. The change stands where the robots cannot be given
// it now: the next read of the robots' keys delivers it.
func (g *Gateway) deliverSSHKeysToRobots(ctx context.Context) {
	if err := g.syncRobotSSHKeys(ctx); err != nil {
		log.FromContext(ctx).Error(err, "Cannot deliver the operators' ssh keys to the robots")
	}
}

// syncRobotSSHKeys makes the job secret robot-ssh-keys hold the SSH key page's keys, for every cluster with robots.
// It is called after every change of the keys and whenever the robots' keys are read.
func (g *Gateway) syncRobotSSHKeys(ctx context.Context) error {
	secret, err := g.getSSHKeySecret(ctx)
	if err != nil {
		return err
	}
	if secret == nil {
		secret = &corev1.Secret{}
	}
	robots, err := g.robotSSHNodes(ctx)
	if err != nil {
		return err
	}
	clusters := map[string]bool{}
	for _, robot := range robots {
		clusters[robot.Namespace] = true
	}
	if len(clusters) == 0 {
		return nil
	}
	want := jobSecretRequest{Name: robotSSHKeysSecret, Description: "运维人员的 SSH 公钥（SSH 公钥页），s1u-robot 放到每台机器人的 x86 和 Orin 上；由网关维护，不要手改",
		Data: map[string]string{robotSSHKeysKey: operatorAuthorizedKeys(secret)}}
	for cluster := range clusters {
		want.Clusters = append(want.Clusters, cluster)
	}
	sort.Strings(want.Clusters)
	current, err := g.rawClient.CoreV1().Secrets(g.managementNamespace()).Get(ctx, jobSecretReplicationName(robotSSHKeysSecret), metav1.GetOptions{})
	if err == nil {
		if stored, err := readJobSecret(current); err == nil && stored.Data[robotSSHKeysKey] == want.Data[robotSSHKeysKey] &&
			strings.Join(stored.Clusters, ",") == strings.Join(want.Clusters, ",") {
			return nil
		}
	}
	return putJobSecret(ctx, g.rawClient, g.managementNamespace(), "rlark:ssh-keys", want, true)
}
