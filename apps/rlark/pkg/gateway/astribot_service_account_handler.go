package gateway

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
	"sort"
	"strings"

	"github.com/gin-gonic/gin"
	v1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// A service account is how a program, not a person, calls this API: Fleet's
// Dashboard submitting and stopping Jobs for its operators. It has a role and
// tenants like a user, and one token that does not expire and is revoked by
// rotating it or deleting the account. Only the token's hash is stored. The
// token can be delivered as a job secret, so the program that uses it reads
// it from a mounted file and nobody copies it by hand.
const (
	serviceAccountLabel       = "rlark.io/service-account"
	serviceAccountTokenPrefix = "rlsa."
	serviceAccountSubject     = "service-account:"
)

func serviceAccountSecretName(name string) string { return "rlark-service-account-" + name }

func (g *Gateway) serviceAccountSecret(ctx context.Context, name string) (*v1.Secret, error) {
	secret, err := g.managementSecrets().Get(ctx, serviceAccountSecretName(name), metav1.GetOptions{})
	if errors.IsNotFound(err) || err == nil && secret.Labels[serviceAccountLabel] != "true" {
		return nil, errors.NewNotFound(schema.GroupResource{Resource: "service account"}, name)
	}
	return secret, err
}

type serviceAccountRequest struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Role        string   `json:"role"`
	TenantIDs   []string `json:"tenant_ids"`
	// Deliver, when set, keeps a job secret holding the token on these clusters.
	Deliver *tokenDelivery `json:"deliver"`
}

type tokenDelivery struct {
	Clusters   []string `json:"clusters"`
	SecretName string   `json:"secret_name"`
}

// complete fills in what the request leaves to its defaults, and refuses a name or role there cannot be.
func (req *serviceAccountRequest) complete() *refuse.Refusal {
	req.Name = strings.TrimSpace(req.Name)
	req.Role = cmp.Or(req.Role, "user")
	if len(req.TenantIDs) == 0 {
		req.TenantIDs = []string{tenant.DefaultID}
	}
	validName := len(validation.IsDNS1123Label(req.Name)) == 0 && len(req.Name) <= 40
	if !validName || !slices.Contains([]string{"user", roleOperator, roleAdmin}, req.Role) {
		return refuse.Invalid("name must be a DNS label of at most 40 characters and role user, operator or admin")
	}
	return nil
}

// secret is what is stored of the account, without its token.
func (req *serviceAccountRequest) secret(namespace string) *v1.Secret {
	secret := &v1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name: serviceAccountSecretName(req.Name), Namespace: namespace,
			Labels: map[string]string{serviceAccountLabel: "true"},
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

type serviceAccountView struct {
	Name            string   `json:"name"`
	Description     string   `json:"description"`
	Role            string   `json:"role"`
	TenantIDs       []string `json:"tenantIds"`
	DeliverClusters []string `json:"deliverClusters,omitempty"`
	DeliverSecret   string   `json:"deliverSecret,omitempty"`
	CreatedBy       string   `json:"createdBy,omitempty"`
	CreatedAt       string   `json:"createdAt,omitempty"`
}

func serviceAccountFromSecret(secret *v1.Secret) serviceAccountView {
	list := func(key string) []string {
		if value := string(secret.Data[key]); value != "" {
			return strings.Split(value, ",")
		}
		return nil
	}
	return serviceAccountView{
		Name: string(secret.Data["name"]), Description: string(secret.Data["description"]), Role: string(secret.Data["role"]),
		TenantIDs: list("tenant-ids"), DeliverClusters: list("deliver-clusters"), DeliverSecret: string(secret.Data["deliver-secret"]),
		CreatedBy: secret.Annotations[tenant.CreatedByAnnotation], CreatedAt: stationidentity.Timestamp(&secret.CreationTimestamp),
	}
}

// newServiceAccountToken returns a token and the hash that is stored for it.
func newServiceAccountToken(name string) (string, string, error) {
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return "", "", err
	}
	token := serviceAccountTokenPrefix + name + "." + base64.RawURLEncoding.EncodeToString(random)
	digest := sha256.Sum256([]byte(token))
	return token, hex.EncodeToString(digest[:]), nil
}

// authenticateServiceAccount accepts a bearer token of a service account. The
// account is read on every request, so a rotated or deleted one stops working
// at once. Its tenants become the request's scope directly: a service account
// is not in the user directory. On false it has answered.
func (g *Gateway) authenticateServiceAccount(c *gin.Context, token string) bool {
	refuse := func() bool {
		respondError(c, http.StatusUnauthorized, CodeUnauthorized, "invalid or revoked service account token")
		return false
	}
	name, _, ok := strings.Cut(strings.TrimPrefix(token, serviceAccountTokenPrefix), ".")
	if !ok || len(validation.IsDNS1123Label(name)) != 0 {
		return refuse()
	}
	secret, err := g.serviceAccountSecret(c.Request.Context(), name)
	if errors.IsNotFound(err) {
		return refuse()
	}
	if err != nil {
		log.FromContext(c.Request.Context()).Error(err, "read the service account of a request", "name", name)
		respondError(c, http.StatusServiceUnavailable, CodeUpstreamUnavailable, "the service account cannot be read now")
		return false
	}
	digest := sha256.Sum256([]byte(token))
	if subtle.ConstantTimeCompare([]byte(hex.EncodeToString(digest[:])), secret.Data["token-sha256"]) != 1 {
		return refuse()
	}
	account := serviceAccountFromSecret(secret)
	c.Set(authSubjectKey, serviceAccountSubject+name)
	c.Set(authRoleKey, account.Role)
	if account.Role != roleAdmin {
		c.Set(tenantScopeContextKey, tenantScope{tenants: account.TenantIDs})
	}
	return true
}

// issueServiceAccountToken stores a new token hash and, when the account is
// delivered, replaces the job secret that carries the token. The answer holds the token even when the delivery
// failed (delivery_error): the previous token no longer works, and this one is stored nowhere else.
func (g *Gateway) issueServiceAccountToken(ctx context.Context, subject string, secret *v1.Secret, create bool) (gin.H, error) {
	account := serviceAccountFromSecret(secret)
	token, hash, err := newServiceAccountToken(account.Name)
	if err != nil {
		return nil, err
	}
	secret.Data["token-sha256"] = []byte(hash)
	secrets := g.managementSecrets()
	if create {
		_, err = secrets.Create(ctx, secret, metav1.CreateOptions{})
	} else {
		_, err = secrets.Update(ctx, secret, metav1.UpdateOptions{})
	}
	if err != nil {
		return nil, err
	}
	answer := gin.H{"success": true, "name": account.Name, "token": token}
	if account.DeliverSecret != "" {
		err = g.putJobSecret(ctx, subject, jobSecretRequest{
			Name: account.DeliverSecret, Description: "token of service account " + account.Name, Clusters: account.DeliverClusters,
			Data: map[string]string{"token": token, "service-account": account.Name},
		})
		if err != nil {
			log.FromContext(ctx).Error(err, "deliver the token of a service account", "name", account.Name, "secret", account.DeliverSecret)
			answer["delivery_error"] = err.Error()
		}
	}
	return answer, nil
}

func (g *Gateway) createServiceAccount(c *gin.Context) {
	var req serviceAccountRequest
	if !bindJSON(c, &req) {
		return
	}
	refused := req.complete()
	if refused == nil && req.Deliver != nil {
		// Checked before anything is stored: the account and its delivery are one request.
		refused = g.tokenDeliveryRefusal(c.Request.Context(), req.Deliver)
	}
	if refused != nil {
		respondRefusal(c, refused)
		return
	}
	secret := req.secret(g.managementNamespace())
	tenant.SetIdentity(secret, tenant.DefaultID, c.GetString(authSubjectKey))
	answer, err := g.issueServiceAccountToken(c.Request.Context(), c.GetString(authSubjectKey), secret, true)
	if errors.IsAlreadyExists(err) {
		respondError(c, http.StatusConflict, CodeInvalidRequest, "a service account of this name exists")
		return
	}
	if err != nil {
		respondKubeError(c, fmt.Sprintf("create service account: %v", err), err)
		return
	}
	// The only time the token is shown.
	c.JSON(http.StatusCreated, answer)
}

// tokenDeliveryRefusal is why a new account's token cannot be delivered as asked; nil when it can.
func (g *Gateway) tokenDeliveryRefusal(ctx context.Context, deliver *tokenDelivery) *refuse.Refusal {
	declaration, err := buildJobSecretReplication(g.managementNamespace(), jobSecretRequest{
		Name: deliver.SecretName, Clusters: deliver.Clusters, Data: map[string]string{"token": "x"},
	})
	if err != nil {
		return refuse.Invalid("deliver: " + err.Error())
	}
	// The account replaces and deletes the secret it is delivered as: never one that is somebody else's.
	_, err = g.managementSecrets().Get(ctx, declaration.Name, metav1.GetOptions{})
	if err == nil {
		return refuse.New(http.StatusConflict, CodeInvalidRequest, "deliver: a secret of this name exists")
	}
	if !errors.IsNotFound(err) {
		return refuseKubeError(fmt.Sprintf("read the secret to deliver as: %v", err), err)
	}
	return nil
}

// rotateServiceAccountToken replaces the token; the previous one stops working at once.
func (g *Gateway) rotateServiceAccountToken(c *gin.Context) {
	secret, err := g.serviceAccountSecret(c.Request.Context(), c.Param("name"))
	if err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	answer, err := g.issueServiceAccountToken(c.Request.Context(), c.GetString(authSubjectKey), secret, false)
	if err != nil {
		respondKubeError(c, fmt.Sprintf("rotate service account token: %v", err), err)
		return
	}
	c.JSON(http.StatusOK, answer)
}

func (g *Gateway) listServiceAccounts(c *gin.Context) {
	secrets, err := g.managementSecrets().List(c.Request.Context(), metav1.ListOptions{LabelSelector: serviceAccountLabel + "=true"})
	if err != nil {
		respondKubeError(c, fmt.Sprintf("list service accounts: %v", err), err)
		return
	}
	items := make([]serviceAccountView, 0, len(secrets.Items))
	for i := range secrets.Items {
		items = append(items, serviceAccountFromSecret(&secrets.Items[i]))
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	c.JSON(http.StatusOK, gin.H{"success": true, "data": items})
}

// deleteServiceAccount revokes the token and removes its delivered secret.
func (g *Gateway) deleteServiceAccount(c *gin.Context) {
	secret, err := g.serviceAccountSecret(c.Request.Context(), c.Param("name"))
	if err != nil {
		respondKubeError(c, err.Error(), err)
		return
	}
	secrets := g.managementSecrets()
	if err := secrets.Delete(c.Request.Context(), secret.Name, metav1.DeleteOptions{}); err != nil {
		respondKubeError(c, fmt.Sprintf("delete service account: %v", err), err)
		return
	}
	if delivered := string(secret.Data["deliver-secret"]); delivered != "" {
		err := secrets.Delete(c.Request.Context(), jobSecretReplicationName(delivered), metav1.DeleteOptions{})
		if err != nil && !errors.IsNotFound(err) {
			respondKubeError(c, fmt.Sprintf("remove delivered token: %v", err), err)
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}
