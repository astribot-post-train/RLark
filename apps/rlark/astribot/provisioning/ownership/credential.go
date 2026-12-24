// Package ownership records the identity of credentials written by cluster provisioning.
package ownership

import (
	"context"
	"fmt"
	"maps"

	"github.com/rlinf/rlark/apps/rlark/pkg/common"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	typedcore "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/util/retry"
)

const (
	ProvisionUID  = "rlark.io/cluster-provision-uid"
	credentialUID = "rlark.io/provisioned-credential-uid"

	clusterIDAnnotation = "rlark.io/cluster-id"
)

// WriteCredential claims a new Secret on create. Retries can finish the UID receipt on an already claimed Secret, but
// cannot adopt one from another writer.
func WriteCredential(ctx context.Context, secrets typedcore.SecretInterface, desired *corev1.Secret, owner types.UID) error {
	return retry.OnError(retry.DefaultRetry, func(err error) bool {
		return apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err)
	}, func() error {
		current, err := secrets.Get(ctx, desired.Name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			candidate := desired.DeepCopy()
			metav1.SetMetaDataAnnotation(&candidate.ObjectMeta, ProvisionUID, string(owner))
			current, err = secrets.Create(ctx, candidate, metav1.CreateOptions{})
		}
		if err != nil {
			return err
		}
		receipt := current.Annotations[credentialUID]
		owned := current.Annotations[ProvisionUID] == string(owner) && (receipt == "" || receipt == string(current.UID))
		if !owned || current.DeletionTimestamp != nil {
			return apierrors.NewConflict(corev1.Resource("secrets"), desired.Name, fmt.Errorf("credential does not belong to this cluster provision"))
		}
		current.Data = desired.Data
		metav1.SetMetaDataAnnotation(&current.ObjectMeta, credentialUID, string(current.UID))
		_, err = secrets.Update(ctx, current, metav1.UpdateOptions{})
		return err
	})
}

// AgentCertificate is the Secret of a cluster's agent certificate.
func AgentCertificate(clusterID string, caCert, agentCert, agentKey []byte) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:        common.AgentCertSecretPrefix + clusterID,
			Labels:      map[string]string{common.AgentCertLabelKey: common.AgentCertLabelValue},
			Annotations: map[string]string{clusterIDAnnotation: clusterID},
		},
		Data: map[string][]byte{"ca.crt": caCert, "tls.crt": agentCert, "tls.key": agentKey},
	}
}

// StoreAgentCertificate creates the certificate's Secret, or replaces the certificate in the one that is already this
// cluster's; a Secret of that name which is not is left alone and reported. No cluster provision owns it then.
func StoreAgentCertificate(ctx context.Context, secrets typedcore.SecretInterface, desired *corev1.Secret) error {
	_, err := secrets.Create(ctx, desired, metav1.CreateOptions{})
	if err == nil {
		return nil
	}
	if !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create secret %s: %w", desired.Name, err)
	}
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		existing, err := secrets.Get(ctx, desired.Name, metav1.GetOptions{})
		if err != nil {
			return fmt.Errorf("get secret %s: %w", desired.Name, err)
		}
		if existing.Labels[common.AgentCertLabelKey] != common.AgentCertLabelValue ||
			existing.Annotations[clusterIDAnnotation] != desired.Annotations[clusterIDAnnotation] {
			return fmt.Errorf("secret %s ownership conflict", desired.Name)
		}
		maps.Copy(existing.Data, desired.Data)
		UnbindCredential(existing)
		_, err = secrets.Update(ctx, existing, metav1.UpdateOptions{})
		return err
	})
}

// CredentialMatches is whether the Secret is the very one a making of UID owner wrote.
func CredentialMatches(secret *corev1.Secret, owner types.UID) bool {
	return secret.Annotations[ProvisionUID] == string(owner) &&
		secret.Annotations[credentialUID] == string(secret.UID)
}

// UnbindCredential hands a provisioned credential back to an independent writer.
func UnbindCredential(secret *corev1.Secret) {
	delete(secret.Annotations, ProvisionUID)
	delete(secret.Annotations, credentialUID)
}
