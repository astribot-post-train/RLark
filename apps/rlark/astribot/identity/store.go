package identity

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/rlinf/rlark/apps/rlark/astribot/kubewrite"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodefile"
)

// Store is where a component finds its credential.
type Store interface {
	Put(ctx context.Context, c Component, cred *Credential) error
	// Where says where the credential of c is kept.
	Where(c Component) string
}

// Dir keeps each credential in <dir>/<component>/{kubeconfig,token}, for components started by
// docker compose with that directory mounted.
type Dir string

// Put writes the token first and replaces each file whole, so a component never reads half of one.
func (d Dir) Put(_ context.Context, c Component, cred *Credential) error {
	dir := filepath.Join(string(d), c.Name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for _, f := range []struct {
		name string
		data []byte
	}{{TokenKey, cred.Token}, {KubeconfigKey, cred.Kubeconfig}} {
		// A component that runs as a user of its own was let read the first file.
		if err := nodefile.Rewrite(filepath.Join(dir, f.name), bytes.NewReader(f.data), 0o600); err != nil {
			return err
		}
	}
	return nil
}

func (d Dir) Where(c Component) string { return filepath.Join(string(d), c.Name) }

// Secrets keeps each credential in the Secret RLarkSecretName in a cluster that runs the
// component, mounted whole (not by subPath) so a rotated token reaches the running Pod.
type Secrets struct {
	Client    kubernetes.Interface
	Namespace string
}

func (s Secrets) Put(ctx context.Context, c Component, cred *Credential) error {
	desired := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: RLarkSecretName(c), Namespace: s.Namespace, Labels: map[string]string{LabelIdentity: c.Name}},
		Type:       corev1.SecretTypeOpaque,
		Data:       map[string][]byte{KubeconfigKey: cred.Kubeconfig, TokenKey: cred.Token},
	}
	return PutSecret(ctx, s.Client, desired)
}

// PutSecret creates desired, or gives the Secret of its name desired's type, data and labels and leaves the rest of it.
func PutSecret(ctx context.Context, client kubernetes.Interface, desired *corev1.Secret) error {
	err := kubewrite.Upsert(ctx, client.CoreV1().Secrets(desired.Namespace), desired, func(current *corev1.Secret) {
		current.Type, current.Data = desired.Type, desired.Data
		for key, value := range desired.Labels {
			metav1.SetMetaDataLabel(&current.ObjectMeta, key, value)
		}
	})
	if err != nil {
		return fmt.Errorf("secret %s/%s: %w", desired.Namespace, desired.Name, err)
	}
	return nil
}

func (s Secrets) Where(c Component) string { return "Secret " + s.Namespace + "/" + RLarkSecretName(c) }
