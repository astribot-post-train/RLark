package identity

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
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
		if err := replaceFile(dir, f.name, f.data); err != nil {
			return err
		}
	}
	return nil
}

// replaceFile writes the file whole beside the old one and puts it in its place. A file written again keeps who may
// read it: a component that runs as a user of its own was let read the first one.
func replaceFile(dir, name string, data []byte) error {
	path, tmp := filepath.Join(dir, name), filepath.Join(dir, "."+name)
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if old, err := os.Stat(path); err == nil {
		if err := os.Chmod(tmp, old.Mode().Perm()); err != nil {
			return err
		}
		owner := old.Sys().(*syscall.Stat_t)
		if err := os.Lchown(tmp, int(owner.Uid), int(owner.Gid)); err != nil {
			return err
		}
	}
	return os.Rename(tmp, path)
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
	err := Upsert(ctx, client.CoreV1().Secrets(desired.Namespace), desired, func(current *corev1.Secret) {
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
