package nodeagent

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/rollout"
	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm/constants"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"
)

// HostRun is where a node Agent sees the host's /run.
const HostRun = "/host/run"

// Render returns the node Agent DaemonSet for the declaration. self is the cluster Agent's own Pod.
func (r *Reconciler) Render(declared *rlarkv1alpha1.ClusterNodeAgents, self *corev1.Pod) (*appsv1.DaemonSet, error) {
	if declared.Image == "" {
		return nil, errors.New("the Cluster's spec.nodeAgents.image is not set: node Agents run the image declared for them")
	}

	volumes, mounts, err := credentialMounts(r.Connection, self)
	if err != nil {
		return nil, err
	}
	aliases := self.Spec.HostAliases
	if self.Spec.HostNetwork {
		// Node Agents reach the Server as the cluster Agent does. A Pod cannot resolve the Server's names in
		// the node's network, so resolve them there instead of copying the cluster Agent's host aliases.
		aliases, err = r.serverAliases()
		if err != nil {
			return nil, err
		}
	}
	daemonSet := nodeAgentDaemonSet(r.Namespace, corev1.PodSpec{
		ServiceAccountName: Name,
		NodeSelector:       declared.NodeSelector,
		// The node Agent is the Node's link to RLark and must remain during workload pressure or cordoning.
		PriorityClassName: "system-node-critical",
		Tolerations:       nodeAgentTolerations(),
		HostAliases:       aliases,
		ImagePullSecrets:  self.Spec.ImagePullSecrets,
		// The node server identifies a connecting workload by its host PID.
		HostPID:    true,
		Containers: []corev1.Container{nodeAgentContainer(declared.Image, r.Connection, append(mounts, hostMounts()...))},
		Volumes:    append(volumes, hostVolumes()...),
	})
	// An offline node must not hold the other nodes' node Agents back.
	rollout.Roll(daemonSet, ptr.Deref(declared.Rollout, rlarkv1alpha1.RolloutPolicy{}))
	return daemonSet, nil
}

func nodeAgentDaemonSet(namespace string, pod corev1.PodSpec) *appsv1.DaemonSet {
	selector := map[string]string{"app": Name}
	return &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: Name, Namespace: namespace, Labels: map[string]string{"app": Name, ManagedByLabel: ManagedBy}},
		Spec: appsv1.DaemonSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: selector},
			Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: selector}, Spec: pod},
		},
	}
}

// serverAliases are the Server's names in the cluster Agent's connection (its address and its SSH address) with the
// IPv4 address each resolves to here.
func (r *Reconciler) serverAliases() ([]corev1.HostAlias, error) {
	var hosts []string
	if server, err := url.Parse(r.Connection.ServerAddress); err == nil && server.Hostname() != "" {
		hosts = append(hosts, server.Hostname())
	}
	if ssh := r.Connection.SSHAddress; ssh != "" {
		if host, _, err := net.SplitHostPort(ssh[strings.LastIndex(ssh, "@")+1:]); err == nil {
			hosts = append(hosts, host)
		}
	}
	var aliases []corev1.HostAlias
	for _, host := range hosts {
		aliased := slices.ContainsFunc(aliases, func(a corev1.HostAlias) bool { return slices.Contains(a.Hostnames, host) })
		if net.ParseIP(host) != nil || aliased {
			continue
		}
		addresses, err := r.LookupHost(host)
		if err != nil {
			return nil, fmt.Errorf("resolve %s for the node Agents: %w", host, err)
		}
		i := slices.IndexFunc(addresses, func(a string) bool { return net.ParseIP(a).To4() != nil })
		if i < 0 {
			return nil, fmt.Errorf("%s resolves to no IPv4 address for the node Agents (%v)", host, addresses)
		}
		aliases = append(aliases, corev1.HostAlias{IP: addresses[i], Hostnames: []string{host}})
	}
	return aliases, nil
}

// credentialMounts carries only the cluster Agent's volumes that contain Server credentials.
func credentialMounts(conn Connection, self *corev1.Pod) ([]corev1.Volume, []corev1.VolumeMount, error) {
	var mounts []corev1.VolumeMount
	mounted := func(name string) bool {
		return slices.ContainsFunc(mounts, func(mount corev1.VolumeMount) bool { return mount.Name == name })
	}
	for _, path := range []string{conn.CACert, conn.ClientCert, conn.ClientKey} {
		if path == "" {
			continue
		}
		covering := mountsCovering(self, path)
		if len(covering) == 0 {
			return nil, nil, fmt.Errorf("the cluster Agent's %s is not on a volume of its Pod, so node Agents cannot mount it", path)
		}
		for _, mount := range covering {
			if !mounted(mount.Name) {
				mounts = append(mounts, corev1.VolumeMount{
					Name: mount.Name, MountPath: mount.MountPath, SubPath: mount.SubPath, ReadOnly: true,
				})
			}
		}
	}
	volumes := make([]corev1.Volume, 0, len(mounts))
	for _, mount := range mounts {
		named := slices.IndexFunc(self.Spec.Volumes, func(volume corev1.Volume) bool { return volume.Name == mount.Name })
		volumes = append(volumes, self.Spec.Volumes[named])
	}
	return volumes, mounts, nil
}

// mountsCovering are the mounts of the Pod's containers that path lies under.
func mountsCovering(pod *corev1.Pod, path string) []corev1.VolumeMount {
	var covering []corev1.VolumeMount
	for _, container := range pod.Spec.Containers {
		for _, mount := range container.VolumeMounts {
			if strings.HasPrefix(path, strings.TrimSuffix(mount.MountPath, "/")+"/") {
				covering = append(covering, mount)
			}
		}
	}
	return covering
}

func hostVolumes() []corev1.Volume {
	hostPath := func(path string, kind corev1.HostPathType) corev1.VolumeSource {
		return corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: path, Type: &kind}}
	}
	return []corev1.Volume{
		{Name: "nodeserver-socket", VolumeSource: hostPath("/var/run/rlark", corev1.HostPathDirectoryOrCreate)},
		{Name: "host-run", VolumeSource: hostPath("/run", corev1.HostPathDirectory)},
	}
}

func hostMounts() []corev1.VolumeMount {
	return []corev1.VolumeMount{
		{Name: "nodeserver-socket", MountPath: "/var/run/rlark"},
		// Read-only is enough to connect to a Unix socket; HostToContainer follows a runtime that recreates it.
		{Name: "host-run", MountPath: HostRun, ReadOnly: true, MountPropagation: ptr.To(corev1.MountPropagationHostToContainer)},
	}
}

func nodeAgentArgs(conn Connection) []string {
	args := []string{
		"--mode=node", "--agent-type=" + conn.AgentType, "--server-address=" + conn.ServerAddress,
		"--leader-election=false", "--in-cluster", "--image-pull-enabled=true",
		"--rlark-server-ssh-address=" + conn.SSHAddress,
	}
	for _, flag := range []struct{ name, value string }{
		{"--server-hostname", conn.ServerHostname},
		{"--ca-cert", conn.CACert},
		{"--client-cert", conn.ClientCert},
		{"--client-key", conn.ClientKey},
		{"--rlark-server-ssh-host-key", conn.SSHHostKey},
	} {
		if flag.value != "" {
			args = append(args, flag.name+"="+flag.value)
		}
	}
	if conn.InsecureSkipTLSVerify {
		// Preserve the cluster Agent's declared connection mode for its node Agents.
		args = append(args, "--insecure-skip-tls-verify")
	}
	return args
}

func nodeAgentEnvironment() []corev1.EnvVar {
	field := func(name, path string) corev1.EnvVar {
		reference := &corev1.ObjectFieldSelector{APIVersion: "v1", FieldPath: path}
		return corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{FieldRef: reference}}
	}
	return []corev1.EnvVar{
		field("POD_NAME", "metadata.name"),
		field("POD_NAMESPACE", "metadata.namespace"),
		field("NODE_NAME", "spec.nodeName"),
		field("POD_IP", "status.podIP"),
		{Name: "DISABLE_HTTP2", Value: "true"},
	}
}

func nodeAgentTolerations() []corev1.Toleration {
	exists := corev1.TolerationOpExists
	return []corev1.Toleration{
		{Key: "node-role.kubernetes.io/control-plane", Operator: exists, Effect: corev1.TaintEffectNoSchedule},
		{Key: "node.kubernetes.io/not-ready", Operator: exists, Effect: corev1.TaintEffectNoExecute},
		{Key: "node.kubernetes.io/unreachable", Operator: exists, Effect: corev1.TaintEffectNoExecute},
		{Key: "node.kubernetes.io/disk-pressure", Operator: exists, Effect: corev1.TaintEffectNoSchedule},
		{Key: "node.kubernetes.io/memory-pressure", Operator: exists, Effect: corev1.TaintEffectNoSchedule},
		{Key: "node.kubernetes.io/pid-pressure", Operator: exists, Effect: corev1.TaintEffectNoSchedule},
		{Key: "node.kubernetes.io/unschedulable", Operator: exists, Effect: corev1.TaintEffectNoSchedule},
		{Key: rlarkv1alpha1.LabelNodeCategory, Operator: exists},
		{Key: "rlark.io/node-purpose", Operator: exists},
	}
}

func nodeAgentContainer(image string, conn Connection, mounts []corev1.VolumeMount) corev1.Container {
	return corev1.Container{
		Name: Name, Image: image, ImagePullPolicy: corev1.PullIfNotPresent,
		Command: []string{"/usr/local/bin/agent"}, Args: nodeAgentArgs(conn), Env: nodeAgentEnvironment(),
		Ports: []corev1.ContainerPort{
			{Name: "metrics", ContainerPort: constants.AgentMetricsPort, Protocol: corev1.ProtocolTCP},
			{Name: "probes", ContainerPort: constants.AgentProbePort, Protocol: corev1.ProtocolTCP},
		},
		ReadinessProbe: &corev1.Probe{
			ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{
				Path: "/readyz", Port: intstr.FromInt32(constants.AgentProbePort),
			}},
			// Spelled out although it is the API default to avoid defaulted diffs triggering rewrites.
			PeriodSeconds: 5, TimeoutSeconds: 3, SuccessThreshold: 1, FailureThreshold: 3,
		},
		SecurityContext: &corev1.SecurityContext{Privileged: ptr.To(true)},
		VolumeMounts:    mounts,
	}
}
