package types

import "fmt"

// IsKubernetesDataPlane is what the stock installer can upgrade.
func (c *DeployConfig) IsKubernetesDataPlane() bool {
	return c.Plane == PlaneData && c.Kubernetes != nil
}

// ValidateStockUpgrade accepts a configuration the stock installer can upgrade. label names the request in the error.
func (c *DeployConfig) ValidateStockUpgrade(label string) error {
	if !c.IsKubernetesDataPlane() {
		return fmt.Errorf("%s requires a Kubernetes data-plane DeployConfig", label)
	}
	if err := c.ValidateForUpgrade(); err != nil {
		return fmt.Errorf("validate %s: %w", label, err)
	}
	return nil
}

// InstallCredentialName is the pull Secret rlarkadm makes of a credential: the agent delivers the credential itself
// under its own name.
func InstallCredentialName(name string) string { return name + "-install" }

// ImagePullCredential is one image registry credential as a pull Secret holds it.
type ImagePullCredential struct {
	Name             string `json:"name" yaml:"name"`
	DockerConfigJSON string `json:"dockerConfigJSON" yaml:"docker-config-json"`
}

// AstribotKubernetesEnv is what the site adds to KubernetesEnv. A config naming containerd-socket is refused: node
// agents take the runtime socket from each node's kubeadm.alpha.kubernetes.io/cri-socket annotation.
type AstribotKubernetesEnv struct {
	// ImagePullCredentials are the image registry credentials RLark gives the cluster with its agent's certificate
	// (the Gateway's answer, image_pull_secrets): put in before the agent, whose own image is pulled with them, and
	// kept by the agent from then on.
	ImagePullCredentials []ImagePullCredential `json:"imagePullCredentials,omitempty" yaml:"image-pull-credentials,omitempty"`
}
