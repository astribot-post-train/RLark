package kubernetes

import (
	"context"

	"k8s.io/client-go/kubernetes"

	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
)

// deleteKCPIdentities removes the Secrets the components' kcp credentials were written into.
func deleteKCPIdentities(ctx context.Context, clientset *kubernetes.Clientset) error {
	for _, c := range identity.RLark() {
		if err := deleteSecret(ctx, clientset, identity.RLarkSecretName(c)); err != nil {
			return err
		}
	}
	return nil
}
