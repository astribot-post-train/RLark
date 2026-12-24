// Package jobsecret is how a job secret is kept on the management plane: in the declaration that delivers it.
package jobsecret

import (
	"fmt"

	corev1 "k8s.io/api/core/v1"
	"sigs.k8s.io/yaml"
)

// DeclarationName is the name of the Secret that declares the job secret name.
func DeclarationName(name string) string { return "js-" + name + "-replication" }

// Values are those of the Secret every selected cluster gets: the declaration's manifests hold the delivery, whose
// manifests hold that Secret.
func Values(declaration *corev1.Secret) (map[string]string, error) {
	var deliveries, delivered []corev1.Secret
	if err := yaml.Unmarshal(declaration.Data["manifests"], &deliveries); err != nil || len(deliveries) != 1 {
		return nil, fmt.Errorf("the declaration of %s holds no delivery: %v", declaration.Name, err)
	}
	if err := yaml.Unmarshal(deliveries[0].Data["manifests"], &delivered); err != nil || len(delivered) != 1 {
		return nil, fmt.Errorf("the delivery of %s holds no secret: %v", declaration.Name, err)
	}
	return delivered[0].StringData, nil
}
