package nodeagent

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/rollout"
	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm/constants"
	"github.com/rlinf/rlark/apps/rlark/pkg/utils"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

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
	return nodeAgentDaemonSet(r.Namespace, r.Connection, declared, self, aliases, volumes, mounts), nil
}

// credentialMounts carries only the cluster Agent's volumes that contain Server credentials.
func credentialMounts(conn Connection, self *corev1.Pod) ([]corev1.Volume, []corev1.VolumeMount, error) {
	var volumes []corev1.Volume
	var mounts []corev1.VolumeMount
	for _, path := range []string{conn.CACert, conn.ClientCert, conn.ClientKey} {
		if path == "" {
			continue
		}
		covered := false
		for _, container := range self.Spec.Containers {
			for _, mount := range container.VolumeMounts {
				if !strings.HasPrefix(path, strings.TrimSuffix(mount.MountPath, "/")+"/") {
					continue
				}
				covered = true
				if slices.ContainsFunc(mounts, func(existing corev1.VolumeMount) bool { return existing.Name == mount.Name }) {
					continue
				}
				mounts = append(mounts, corev1.VolumeMount{Name: mount.Name, MountPath: mount.MountPath, SubPath: mount.SubPath, ReadOnly: true})
				volumes = append(volumes, self.Spec.Volumes[slices.IndexFunc(self.Spec.Volumes, func(volume corev1.Volume) bool { return volume.Name == mount.Name })])
			}
		}
		if !covered {
			return nil, nil, fmt.Errorf("the cluster Agent's %s is not on a volume of its Pod, so node Agents cannot mount it", path)
		}
	}
	return volumes, mounts, nil
}

func nodeAgentArgs(conn Connection) []string {
	args := []string{
		"--mode=node", "--agent-type=" + conn.AgentType, "--server-address=" + conn.ServerAddress,
		"--leader-election=false", "--in-cluster", "--image-pull-enabled=true",
		"--rlark-server-ssh-address=" + conn.SSHAddress,
	}
	for _, flag := range [][2]string{{"--server-hostname", conn.ServerHostname}, {"--ca-cert", conn.CACert}, {"--client-cert", conn.ClientCert}, {"--client-key", conn.ClientKey}, {"--rlark-server-ssh-host-key", conn.SSHHostKey}} {
		if flag[1] != "" {
			args = append(args, flag[0]+"="+flag[1])
		}
	}
	if conn.InsecureSkipTLSVerify {
		// Preserve the cluster Agent's declared connection mode for its node Agents.
		args = append(args, "--insecure-skip-tls-verify")
	}
	return args
}

func nodeAgentDaemonSet(namespace string, conn Connection, declared *rlarkv1alpha1.ClusterNodeAgents, self *corev1.Pod, aliases []corev1.HostAlias, volumes []corev1.Volume, mounts []corev1.VolumeMount) *appsv1.DaemonSet {
	directoryOrCreate := corev1.HostPathDirectoryOrCreate
	directory := corev1.HostPathDirectory
	volumes = append(volumes,
		corev1.Volume{Name: "nodeserver-socket", VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/var/run/rlark", Type: &directoryOrCreate}}},
		corev1.Volume{Name: "host-run", VolumeSource: corev1.VolumeSource{HostPath: &corev1.HostPathVolumeSource{Path: "/run", Type: &directory}}},
	)
	propagation := corev1.MountPropagationHostToContainer
	mounts = append(mounts,
		corev1.VolumeMount{Name: "nodeserver-socket", MountPath: "/var/run/rlark"},
		// Read-only is enough to connect to a Unix socket; HostToContainer follows a runtime that recreates it.
		corev1.VolumeMount{Name: "host-run", MountPath: HostRun, ReadOnly: true, MountPropagation: &propagation},
	)
	selector := map[string]string{"app": Name}
	daemonSet := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: Name, Namespace: namespace, Labels: map[string]string{"app": Name, ManagedByLabel: ManagedBy}},
		Spec: appsv1.DaemonSetSpec{
			Selector: &metav1.LabelSelector{MatchLabels: selector},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: selector},
				Spec:       nodeAgentPodSpec(declared, self, aliases, volumes, mounts, conn),
			},
		},
	}
	var policy rlarkv1alpha1.RolloutPolicy
	if declared.Rollout != nil {
		policy = *declared.Rollout
	}
	// An offline node must not hold the other nodes' node Agents back.
	rollout.Roll(daemonSet, policy)
	return daemonSet
}

func nodeAgentEnvironment() []corev1.EnvVar {
	field := func(name, path string) corev1.EnvVar {
		return corev1.EnvVar{Name: name, ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{APIVersion: "v1", FieldPath: path}}}
	}
	return []corev1.EnvVar{field("POD_NAME", "metadata.name"), field("POD_NAMESPACE", "metadata.namespace"), field("NODE_NAME", "spec.nodeName"), field("POD_IP", "status.podIP"), {Name: "DISABLE_HTTP2", Value: "true"}}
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

func nodeAgentPodSpec(declared *rlarkv1alpha1.ClusterNodeAgents, self *corev1.Pod, aliases []corev1.HostAlias, volumes []corev1.Volume, mounts []corev1.VolumeMount, conn Connection) corev1.PodSpec {
	return corev1.PodSpec{
		ServiceAccountName: Name,
		NodeSelector:       declared.NodeSelector,
		// The node Agent is the Node's link to RLark and must remain during workload pressure or cordoning.
		PriorityClassName: "system-node-critical",
		Tolerations:       nodeAgentTolerations(),
		HostAliases:       aliases,
		ImagePullSecrets:  self.Spec.ImagePullSecrets,
		// The node server identifies a connecting workload by its host PID.
		HostPID:    true,
		Containers: []corev1.Container{nodeAgentContainer(declared.Image, mounts, conn)},
		Volumes:    volumes,
	}
}

func nodeAgentContainer(image string, mounts []corev1.VolumeMount, conn Connection) corev1.Container {
	return corev1.Container{
		Name: Name, Image: image, ImagePullPolicy: corev1.PullIfNotPresent,
		Command: []string{"/usr/local/bin/agent"}, Args: nodeAgentArgs(conn), Env: nodeAgentEnvironment(),
		Ports: []corev1.ContainerPort{
			{Name: "metrics", ContainerPort: constants.AgentMetricsPort, Protocol: corev1.ProtocolTCP},
			{Name: "probes", ContainerPort: constants.AgentProbePort, Protocol: corev1.ProtocolTCP},
		},
		ReadinessProbe: &corev1.Probe{
			ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/readyz", Port: intstr.FromInt32(constants.AgentProbePort)}},
			// Spelled out although it is the API default to avoid defaulted diffs triggering rewrites.
			PeriodSeconds: 5, TimeoutSeconds: 3, SuccessThreshold: 1, FailureThreshold: 3,
		},
		SecurityContext: &corev1.SecurityContext{Privileged: utils.Ptr(true)},
		VolumeMounts:    mounts,
	}
}
