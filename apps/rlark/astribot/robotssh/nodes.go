// Package robotssh lets the machines people work from and the nodes know each other's ssh keys through RLark. A key on
// the SSH key page (rlark-ssh-keys) is also the right to log in to every node: the job secret robot-ssh-keys holds those
// keys as one authorized_keys file, delivered to every cluster, where the Addon s1u-robot puts them on each robot's x86
// and Orin and the Addon node-ssh-keys on every other node. Each node publishes its own keys, host and client, on its
// Node; they are gathered here, as an ssh_config that names every node and Orin and as the known_hosts that trusts them.
package robotssh

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkclient "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/typed/rlark.io/v1alpha1"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// What a node publishes on its Node.
const (
	X86Annotation  = "rlark.io/ssh-keys"
	OrinAnnotation = "rlark.io/orin-ssh-keys"
	VRAnnotation   = "rlark.io/vr" // the VR headsets on the robot's Orin and the adb keys they are asked to trust
)

// Keys is what one computer of a node publishes: the account to log in as, its address on the way there,
// its host keys and the public keys of its accounts' own keys.
type Keys struct {
	Account string   `json:"account"`
	Address string   `json:"address,omitempty"`
	Host    []string `json:"host"`
	Clients []string `json:"clients"`
}

// Node is a node as its keys are told: a robot, or another that has published its own.
type Node struct {
	Name        string `json:"name"`
	Namespace   string `json:"namespace"`
	DisplayName string `json:"displayName,omitempty"`
	Address     string `json:"address"`
	X86         *Keys  `json:"x86"`
	Orin        *Keys  `json:"orin"`
	// VR is what the robot's Orin publishes of its VR headsets (s1u-robot's orin container): state, headsets
	// (serial, name, usb, browser, devtools) and keys (role, public, fingerprint); null before it has.
	VR json.RawMessage `json:"vr"`
}

// List is the Nodes in every cluster that are robots or have published their keys, by name.
func List(ctx context.Context, client rlarkclient.NodeInterface) ([]Node, error) {
	nodes, err := client.List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	robots := make([]Node, 0, len(nodes.Items))
	for _, node := range nodes.Items {
		if _, robot := node.Labels[stationv1alpha1.RobotModelLabel]; !robot && node.Annotations[X86Annotation] == "" {
			continue
		}
		robot := Node{Name: node.Name, Namespace: node.Namespace, DisplayName: node.Spec.DisplayName}
		for _, address := range node.Status.Addresses {
			if address.Type == corev1.NodeInternalIP {
				robot.Address = address.Address
			}
		}
		robot.X86 = published(node.Annotations[X86Annotation])
		robot.Orin = published(node.Annotations[OrinAnnotation])
		if vr := node.Annotations[VRAnnotation]; json.Valid([]byte(vr)) {
			robot.VR = json.RawMessage(vr)
		}
		robots = append(robots, robot)
	}
	sort.Slice(robots, func(i, j int) bool { return robots[i].Name < robots[j].Name })
	return robots, nil
}

// published is what a robot's computer published, or nil before it has (or what it wrote cannot be read).
func published(raw string) *Keys {
	var keys Keys
	if json.Unmarshal([]byte(raw), &keys) != nil {
		return nil
	}
	return &keys
}

// Config is an ssh_config with a Host <node> for each node (a robot's x86) and <node>-orin for a robot's Orin through
// the x86.
func Config(robots []Node) string {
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

// KnownHosts trusts the computers by the aliases Config gives them: every Orin has the same address on its
// robot's own network.
func KnownHosts(robots []Node) string {
	var text strings.Builder
	trust := func(alias string, computer *Keys) {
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
