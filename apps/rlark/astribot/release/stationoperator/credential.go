package stationoperator

import (
	"context"
	"errors"

	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/release"
	"github.com/rlinf/rlark/astribot/station/memberclient"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/util/retry"
)

// credentialNamespace is the management plane's namespace of the credentials of a role.
func credentialNamespace(role string) string { return "station-operator-" + role + "-credentials" }

// publishCredential keeps a role's token in a member as its kubeconfig in the management plane, once the
// role proves through it to hold exactly its permissions.
func publishCredential(ctx context.Context, member, management kubernetes.Interface, trusted *rest.Config, cluster, role string) error {
	component := identity.Component{Name: "station-operator-" + role, Namespace: accountNamespace, ServiceAccount: role}
	account, err := member.CoreV1().ServiceAccounts(accountNamespace).Get(ctx, role, metav1.GetOptions{})
	if err != nil {
		return err
	}
	token, err := currentToken(ctx, member, component, account)
	if err != nil {
		return err
	}
	config := release.Kubeconfig(cluster, trusted.Host, trusted.ServerName, trusted.CAData, role, string(token.Data[identity.TokenKey]))
	clientConfig, err := clientcmd.NewDefaultClientConfig(*config, nil).ClientConfig()
	if err != nil {
		return err
	}
	actual, err := kubernetes.NewForConfig(clientConfig)
	if err != nil {
		return err
	}
	if err := verifiers[role](ctx, actual); err != nil {
		return err
	}

	data, err := clientcmd.Write(*config)
	if err != nil {
		return err
	}
	return writeCredential(ctx, management, cluster, role, map[string][]byte{
		"kubeconfig": data, "service-account-name": []byte(role), "service-account-namespace": []byte(accountNamespace),
		"service-account-uid": []byte(account.UID), "audience": []byte("kubernetes-service-account"),
	})
}

// writeCredential writes the credential's Secret, but never over one of another cluster.
func writeCredential(ctx context.Context, management kubernetes.Interface, cluster, role string, data map[string][]byte) error {
	secrets := management.CoreV1().Secrets(credentialNamespace(role))
	name := memberclient.SecretName(cluster)
	return retry.OnError(retry.DefaultBackoff, func(err error) bool {
		return apierrors.IsAlreadyExists(err) || apierrors.IsConflict(err)
	}, func() error {
		current, err := secrets.Get(ctx, name, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			_, err = secrets.Create(ctx, &corev1.Secret{Data: data, ObjectMeta: metav1.ObjectMeta{
				Name: name, Annotations: map[string]string{memberclient.ClusterIDAnnotation: cluster},
			}}, metav1.CreateOptions{})
			return err
		}
		if err != nil {
			return err
		}
		if current.Annotations[memberclient.ClusterIDAnnotation] != cluster {
			return errors.New("refusing to replace a credential with different ownership")
		}
		current.Data = data
		_, err = secrets.Update(ctx, current, metav1.UpdateOptions{})
		return err
	})
}

// currentToken is the newest token Secret of the role's current ServiceAccount, or a new one.
func currentToken(ctx context.Context, member kubernetes.Interface, component identity.Component, account *corev1.ServiceAccount) (*corev1.Secret, error) {
	tokens, err := identity.Tokens(ctx, member, component)
	if err != nil {
		return nil, err
	}
	for i := len(tokens) - 1; i >= 0; i-- {
		item := &tokens[i]
		if item.Type == corev1.SecretTypeServiceAccountToken &&
			item.Annotations[corev1.ServiceAccountNameKey] == component.ServiceAccount &&
			item.Annotations[corev1.ServiceAccountUIDKey] == string(account.UID) && len(item.Data[identity.TokenKey]) != 0 {
			return item, nil
		}
	}
	return identity.NewToken(ctx, member, component)
}
