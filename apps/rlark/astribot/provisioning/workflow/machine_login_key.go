package workflow

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationmember"
	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// machineLoginKeySecret holds RLark's own SSH key: the first password login of a cluster's first machine or a joined
// machine authorizes it for root, so retrying a stage that logs in needs no password.
const machineLoginKeySecret = "rlark-machine-login"

// loginKey reads RLark's login key, made the first time it is needed.
func (g *Service) loginKey(ctx context.Context) (ssh.Signer, error) {
	secrets := g.rawClient.CoreV1().Secrets(stationmember.CredentialNamespace)
	secret, err := secrets.Get(ctx, machineLoginKeySecret, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, private, _ := ed25519.GenerateKey(rand.Reader)
		block, _ := ssh.MarshalPrivateKey(private, "rlark-login")
		secret, err = secrets.Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: machineLoginKeySecret},
			Data: map[string][]byte{"key": pem.EncodeToMemory(block)}}, metav1.CreateOptions{})
		if apierrors.IsAlreadyExists(err) {
			secret, err = secrets.Get(ctx, machineLoginKeySecret, metav1.GetOptions{})
		}
	}
	if err != nil {
		return nil, err
	}
	return ssh.ParsePrivateKey(secret.Data["key"])
}
