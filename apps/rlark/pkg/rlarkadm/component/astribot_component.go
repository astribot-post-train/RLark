package component

import (
	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm/constants"
	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm/types"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// StockDataPlaneComponents retains the separate cluster and node Agent
// workloads for the explicitly opted-in stock installer.
func StockDataPlaneComponents(cfg *types.DeployConfig) []types.Component {
	if cfg.Plane != types.PlaneData || cfg.Kubernetes == nil {
		return nil
	}
	return componentsForPlane(cfg, components)
}

// siteComponents are the official ones (component.go, as upstream has it) with these differences:
// no node agent DaemonSet (the node agents are the Cluster's declaration, spec.nodeAgents, which the cluster
// agent keeps as its DaemonSet); the cluster agent on its own ports with a readiness probe; and each
// control-plane component reaching kcp with its own credential instead of kcp's administrator kubeconfig.
var siteComponents = customize(components)

func customize(official []types.Component) []types.Component {
	var result []types.Component
	for _, c := range official {
		switch c.Name {
		case constants.ComponentAgentNode:
			continue
		case constants.ComponentAgent:
			c.Port, c.MetricsPort = constants.AgentProbePort, constants.AgentMetricsPort
			c.ProbeFn = clusterAgentProbes
		case constants.ComponentGateway, constants.ComponentControllerManager, constants.ComponentServer:
			c = withOwnKCPCredential(c)
		}
		result = append(result, c)
	}
	return result
}

// clusterAgentProbes: ready once the agent's first watches of the management plane and of its cluster have synced.
func clusterAgentProbes(*types.DeployConfig) (liveness, readiness *corev1.Probe) {
	return nil, &corev1.Probe{
		ProbeHandler:     corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/readyz", Port: intstr.FromInt32(constants.AgentProbePort)}},
		PeriodSeconds:    5,
		TimeoutSeconds:   3,
		FailureThreshold: 3,
	}
}

// withOwnKCPCredential puts c's own kcp credential in the place of kcp's administrator kubeconfig, which c has
// only when the management API is kcp's.
func withOwnKCPCredential(c types.Component) types.Component {
	officialArgs, officialVolumes := c.ArgsFn, c.VolumeFn
	c.ArgsFn = func(cfg *types.DeployConfig) []string {
		args := officialArgs(cfg)
		for i := range args {
			if args[i] == constants.KCPKubeconfigPath {
				args[i] = constants.KCPCredentialDir + "/" + identity.KubeconfigKey
			}
		}
		return args
	}
	volume, mount := kcpCredentialVolume(c.Name)
	c.VolumeFn = func(cfg *types.DeployConfig) ([]corev1.Volume, []corev1.VolumeMount) {
		volumes, mounts := officialVolumes(cfg)
		for i := range volumes {
			if volumes[i].Name == adminKubeconfigVolume {
				volumes[i] = volume
			}
		}
		for i := range mounts {
			if mounts[i].Name == adminKubeconfigVolume {
				mounts[i] = mount
			}
		}
		return volumes, mounts
	}
	return c
}

// adminKubeconfigVolume is the official volume of kcp's administrator kubeconfig (kubeconfigVolume).
const adminKubeconfigVolume = "kcp-kubeconfig"

// kcpCredentialVolume mounts the component's own kcp credential (rlarkadm identity), whole and not by
// subPath, so a rotated token reaches the running Pod.
func kcpCredentialVolume(name string) (corev1.Volume, corev1.VolumeMount) {
	secret := identity.RLarkSecretName(identity.Component{Name: name})
	return corev1.Volume{
			Name:         "kcp-credential",
			VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: secret}},
		},
		corev1.VolumeMount{Name: "kcp-credential", MountPath: constants.KCPCredentialDir, ReadOnly: true}
}

// credentialPullSecrets names, for each credential RLark gave the cluster, the installer's copy, which pulls the
// agent's first image, and the delivered one, which follows the credential.
func credentialPullSecrets(cfg *types.DeployConfig) []corev1.LocalObjectReference {
	var secrets []corev1.LocalObjectReference
	for _, credential := range cfg.Kubernetes.ImagePullCredentials {
		secrets = append(secrets, corev1.LocalObjectReference{Name: types.InstallCredentialName(credential.Name)}, corev1.LocalObjectReference{Name: credential.Name})
	}
	return secrets
}

// placeClusterAgent recreates the cluster Agent instead of rolling it: old and new side by side would flip what it
// renders from its flags back and forth. It uses the node's network (its /etc/hosts and tunnel) to reach the
// management plane, and runs on the control plane, the site machine that is always there.
func placeClusterAgent(dep *appsv1.Deployment, c *types.Component) {
	if c.Name != constants.ComponentAgent {
		return
	}
	dep.Spec.Strategy = appsv1.DeploymentStrategy{Type: appsv1.RecreateDeploymentStrategyType}
	spec := &dep.Spec.Template.Spec
	spec.HostNetwork, spec.DNSPolicy = true, corev1.DNSClusterFirstWithHostNet
	spec.Tolerations = []corev1.Toleration{{Key: constants.ControlPlaneNodeRole, Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule}}
	spec.Affinity = &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{PreferredDuringSchedulingIgnoredDuringExecution: []corev1.PreferredSchedulingTerm{{
		Weight: 100, Preference: corev1.NodeSelectorTerm{MatchExpressions: []corev1.NodeSelectorRequirement{{Key: constants.ControlPlaneNodeRole, Operator: corev1.NodeSelectorOpExists}}},
	}}}}
}
