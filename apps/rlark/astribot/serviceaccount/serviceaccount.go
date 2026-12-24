// Package serviceaccount keeps service accounts: how a program, not a person, calls the API, as Fleet's Dashboard does
// submitting and stopping Jobs for its operators. An account has a role and tenants like a user, and one token that does
// not expire and is revoked by rotating it or deleting the account. Only the token's hash is stored. The token can be
// delivered as a job secret, so the program that uses it reads it from a mounted file and nobody copies it by hand.
package serviceaccount

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"strings"

	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"

	"github.com/rlinf/rlark/apps/rlark/astribot/jobsecret"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

const (
	// Label marks the Secret an account is stored in.
	Label = "rlark.io/service-account"
	// TokenPrefix tells an account's token from a user's.
	TokenPrefix = "rlsa."
)

// SecretName is the Secret the account is stored in.
func SecretName(name string) string { return "rlark-service-account-" + name }

// Request asks for a new account.
type Request struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Role        string   `json:"role"`
	TenantIDs   []string `json:"tenant_ids"`
	// Deliver, when set, keeps a job secret holding the token on these clusters.
	Deliver *Delivery `json:"deliver"`
}

type Delivery struct {
	Clusters   []string `json:"clusters"`
	SecretName string   `json:"secret_name"`
}

// complete fills in what the request leaves to its defaults, and refuses a name or role there cannot be.
func (req *Request) complete() *refuse.Refusal {
	req.Name = strings.TrimSpace(req.Name)
	req.Role = cmp.Or(req.Role, "user")
	if len(req.TenantIDs) == 0 {
		req.TenantIDs = []string{tenant.DefaultID}
	}
	validName := len(validation.IsDNS1123Label(req.Name)) == 0 && len(req.Name) <= 40
	if !validName || !slices.Contains([]string{"user", "operator", "admin"}, req.Role) {
		return refuse.Invalid("name must be a DNS label of at most 40 characters and role user, operator or admin")
	}
	return nil
}

// secret is what is stored of the account, without its token.
func (req *Request) secret(namespace string) *v1.Secret {
	secret := &v1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name: SecretName(req.Name), Namespace: namespace, Labels: map[string]string{Label: "true"},
		},
		Type: v1.SecretTypeOpaque,
		Data: map[string][]byte{
			"name": []byte(req.Name), "description": []byte(req.Description), "role": []byte(req.Role),
			"tenant-ids": []byte(strings.Join(req.TenantIDs, ",")),
		},
	}
	if req.Deliver != nil {
		secret.Data["deliver-clusters"] = []byte(strings.Join(req.Deliver.Clusters, ","))
		secret.Data["deliver-secret"] = []byte(req.Deliver.SecretName)
	}
	return secret
}

// Account is what a listing says of an account: nothing of its token.
type Account struct {
	Name            string   `json:"name"`
	Description     string   `json:"description"`
	Role            string   `json:"role"`
	TenantIDs       []string `json:"tenantIds"`
	DeliverClusters []string `json:"deliverClusters,omitempty"`
	DeliverSecret   string   `json:"deliverSecret,omitempty"`
	CreatedBy       string   `json:"createdBy,omitempty"`
	CreatedAt       string   `json:"createdAt,omitempty"`
}

func accountOf(secret *v1.Secret) Account {
	list := func(key string) []string {
		if value := string(secret.Data[key]); value != "" {
			return strings.Split(value, ",")
		}
		return nil
	}
	return Account{
		Name: string(secret.Data["name"]), Description: string(secret.Data["description"]), Role: string(secret.Data["role"]),
		TenantIDs: list("tenant-ids"), DeliverClusters: list("deliver-clusters"), DeliverSecret: string(secret.Data["deliver-secret"]),
		CreatedBy: secret.Annotations[tenant.CreatedByAnnotation], CreatedAt: stationidentity.Timestamp(&secret.CreationTimestamp),
	}
}

// Issued has a new token, the only time it is shown.
type Issued struct {
	Success bool   `json:"success"`
	Name    string `json:"name"`
	Token   string `json:"token"`
	// DeliveryError is why the job secret does not have the token: the previous one no longer works all the same, and
	// this one is stored nowhere else.
	DeliveryError string `json:"delivery_error,omitempty"`
}

// Store keeps the accounts among the Secrets of the management plane's Namespace, and delivers their tokens as
// JobSecrets.
type Store struct {
	Secrets    corev1client.SecretInterface
	Namespace  string
	JobSecrets jobsecret.Store
}

func noAccount(name string) error {
	return apierrors.NewNotFound(schema.GroupResource{Resource: "service account"}, name)
}

func (s Store) read(ctx context.Context, name string) (*v1.Secret, error) {
	secret, err := s.Secrets.Get(ctx, SecretName(name), metav1.GetOptions{})
	if apierrors.IsNotFound(err) || err == nil && secret.Labels[Label] != "true" {
		return nil, noAccount(name)
	}
	return secret, err
}

// Authenticate is the account of a token, read each time, so a rotated token or a deleted account stops working at
// once. A token no account has is a NotFound error.
func (s Store) Authenticate(ctx context.Context, token string) (Account, error) {
	name, _, _ := strings.Cut(strings.TrimPrefix(token, TokenPrefix), ".")
	if len(validation.IsDNS1123Label(name)) != 0 {
		return Account{}, noAccount(name)
	}
	secret, err := s.read(ctx, name)
	if err != nil {
		return Account{Name: name}, err
	}
	if subtle.ConstantTimeCompare([]byte(hashOf(token)), secret.Data["token-sha256"]) != 1 {
		return Account{}, noAccount(name)
	}
	return accountOf(secret), nil
}

func hashOf(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}

// issue stores the account with the hash of a new token and, when the account is delivered, replaces the job secret
// that carries the token.
func (s Store) issue(ctx context.Context, subject string, secret *v1.Secret, store func(*v1.Secret) error) (Issued, error) {
	account := accountOf(secret)
	random := make([]byte, 32)
	_, _ = rand.Read(random) // it never fails: the process ends instead
	token := TokenPrefix + account.Name + "." + base64.RawURLEncoding.EncodeToString(random)
	secret.Data["token-sha256"] = []byte(hashOf(token))
	if err := store(secret); err != nil {
		return Issued{}, err
	}
	issued := Issued{Success: true, Name: account.Name, Token: token}
	if account.DeliverSecret != "" {
		err := s.JobSecrets.Put(ctx, subject, jobsecret.Secret{
			Name: account.DeliverSecret, Description: "token of service account " + account.Name, Clusters: account.DeliverClusters,
			Data: map[string]string{"token": token, "service-account": account.Name},
		})
		if err != nil {
			log.FromContext(ctx).Error(err, "deliver the token of a service account", "name", account.Name, "secret", account.DeliverSecret)
			issued.DeliveryError = err.Error()
		}
	}
	return issued, nil
}

func (s Store) Create(ctx context.Context, subject string, request Request) (Issued, error) {
	if refused := request.complete(); refused != nil {
		return Issued{}, refused
	}
	if request.Deliver != nil {
		// Checked before anything is stored: the account and its delivery are one request.
		if err := s.deliverable(ctx, request.Deliver); err != nil {
			return Issued{}, err
		}
	}
	secret := request.secret(s.Namespace)
	tenant.SetIdentity(secret, tenant.DefaultID, subject)
	return s.issue(ctx, subject, secret, func(secret *v1.Secret) error {
		_, err := s.Secrets.Create(ctx, secret, metav1.CreateOptions{})
		switch {
		case apierrors.IsAlreadyExists(err):
			return refuse.New(http.StatusConflict, refuse.InvalidRequest, "a service account of this name exists")
		case err != nil:
			return fmt.Errorf("create service account: %w", err)
		}
		return nil
	})
}

// deliverable is why a new account's token cannot be delivered as asked; nil when it can.
func (s Store) deliverable(ctx context.Context, deliver *Delivery) error {
	declaration, err := jobsecret.Declaration(s.Namespace, jobsecret.Secret{
		Name: deliver.SecretName, Clusters: deliver.Clusters, Data: map[string]string{"token": "x"},
	})
	if err != nil {
		return refuse.Invalid("deliver: " + err.Error())
	}
	// The account replaces and deletes the secret it is delivered as: never one that is somebody else's.
	_, err = s.Secrets.Get(ctx, declaration.Name, metav1.GetOptions{})
	switch {
	case err == nil:
		return refuse.New(http.StatusConflict, refuse.InvalidRequest, "deliver: a secret of this name exists")
	case !apierrors.IsNotFound(err):
		return fmt.Errorf("read the secret to deliver as: %w", err)
	}
	return nil
}

// Rotate replaces the token; the previous one stops working at once.
func (s Store) Rotate(ctx context.Context, subject, name string) (Issued, error) {
	secret, err := s.read(ctx, name)
	if err != nil {
		return Issued{}, err
	}
	return s.issue(ctx, subject, secret, func(secret *v1.Secret) error {
		if _, err := s.Secrets.Update(ctx, secret, metav1.UpdateOptions{}); err != nil {
			return fmt.Errorf("rotate service account token: %w", err)
		}
		return nil
	})
}

// List is every account, by name.
func (s Store) List(ctx context.Context) ([]Account, error) {
	secrets, err := s.Secrets.List(ctx, metav1.ListOptions{LabelSelector: Label + "=true"})
	if err != nil {
		return nil, fmt.Errorf("list service accounts: %w", err)
	}
	accounts := make([]Account, 0, len(secrets.Items))
	for i := range secrets.Items {
		accounts = append(accounts, accountOf(&secrets.Items[i]))
	}
	slices.SortFunc(accounts, func(a, b Account) int { return strings.Compare(a.Name, b.Name) })
	return accounts, nil
}

// Delete revokes the token and removes its delivered secret.
func (s Store) Delete(ctx context.Context, name string) error {
	secret, err := s.read(ctx, name)
	if err != nil {
		return err
	}
	if err := s.Secrets.Delete(ctx, secret.Name, metav1.DeleteOptions{}); err != nil {
		return fmt.Errorf("delete service account: %w", err)
	}
	if delivered := accountOf(secret).DeliverSecret; delivered != "" {
		if err := s.JobSecrets.Delete(ctx, delivered); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("remove delivered token: %w", err)
		}
	}
	return nil
}
