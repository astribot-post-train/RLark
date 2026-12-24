// Package identity gives every component that talks to the management plane (kcp) an identity of its
// own: a ServiceAccount in kcp's root workspace, the permissions it needs and a token kcp signs with
// its service-account key. kcp writes its administrator's credential anew at every start; these
// tokens outlive that, because the key they are signed with is kept in kcp's data.
//
// A component is given a kubeconfig that reads its token from the file next to it, so a rotated token
// is taken up within a minute (or at the first 401) without a restart.
package identity

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"k8s.io/client-go/util/retry"
)

// LabelIdentity marks the token Secrets of an identity with the component's name.
const LabelIdentity = "rlark.io/identity"

// KubeconfigKey and TokenKey are the names of a component's kubeconfig and token, as files in its
// directory or keys of its Secret.
const (
	KubeconfigKey = "kubeconfig"
	TokenKey      = "token"
)

// Component is one client of the management plane.
type Component struct {
	// Name names the identity: its directory, its Secret and the label of its tokens.
	Name           string
	Namespace      string
	ServiceAccount string
	// Rules, when set, are granted through a ClusterRole of the component's name.
	Rules []rbacv1.PolicyRule
	// ClusterRole, when set, is an existing ClusterRole bound to the component.
	ClusterRole string
}

// Credential is what a component is given: its kubeconfig (which reads the token from the file
// TokenKey next to it) and its token.
type Credential struct {
	Kubeconfig []byte
	Token      []byte
	// Secret is the token Secret in kcp the token comes from.
	Secret string
}

// Ensure makes the component's ServiceAccount and permissions what they should be.
func Ensure(ctx context.Context, kcp kubernetes.Interface, c Component) error {
	if err := CreateNamespace(ctx, kcp, c.Namespace); err != nil {
		return fmt.Errorf("namespace %s: %w", c.Namespace, err)
	}
	account := &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: c.ServiceAccount, Namespace: c.Namespace}}
	if _, err := kcp.CoreV1().ServiceAccounts(c.Namespace).Create(ctx, account, metav1.CreateOptions{}); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("service account %s/%s: %w", c.Namespace, c.ServiceAccount, err)
	}
	role, binding := c.Permissions()
	if role != nil {
		err := Upsert(ctx, kcp.RbacV1().ClusterRoles(), role, func(current *rbacv1.ClusterRole) { current.Rules = role.Rules })
		if err != nil {
			return fmt.Errorf("cluster role %s: %w", role.Name, err)
		}
	}
	if binding == nil {
		return nil
	}
	if err := bind(ctx, kcp, binding); err != nil {
		return fmt.Errorf("cluster role binding %s: %w", binding.Name, err)
	}
	return nil
}

// CreateNamespace makes the namespace where there is none.
func CreateNamespace(ctx context.Context, cluster kubernetes.Interface, name string) error {
	_, err := cluster.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		return nil
	}
	return err
}

// Permissions are the ClusterRole of the component's Rules and the binding of its role, both of the component's name;
// nil where it has none.
func (c Component) Permissions() (role *rbacv1.ClusterRole, binding *rbacv1.ClusterRoleBinding) {
	typeMeta := func(kind string) metav1.TypeMeta {
		return metav1.TypeMeta{APIVersion: rbacv1.SchemeGroupVersion.String(), Kind: kind}
	}
	bound := c.ClusterRole
	if c.Rules != nil {
		bound = c.Name
		role = &rbacv1.ClusterRole{TypeMeta: typeMeta("ClusterRole"), ObjectMeta: metav1.ObjectMeta{Name: bound}, Rules: c.Rules}
	}
	if bound == "" {
		return nil, nil
	}
	return role, &rbacv1.ClusterRoleBinding{
		TypeMeta:   typeMeta("ClusterRoleBinding"),
		ObjectMeta: metav1.ObjectMeta{Name: c.Name},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: bound},
		Subjects:   []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: c.ServiceAccount, Namespace: c.Namespace}},
	}
}

func bind(ctx context.Context, kcp kubernetes.Interface, desired *rbacv1.ClusterRoleBinding) error {
	bindings := kcp.RbacV1().ClusterRoleBindings()
	current, err := bindings.Get(ctx, desired.Name, metav1.GetOptions{})
	if err == nil && current.RoleRef != desired.RoleRef {
		// A binding's role cannot be changed in place.
		if err := bindings.Delete(ctx, desired.Name, metav1.DeleteOptions{}); err != nil {
			return err
		}
	}
	return Upsert(ctx, bindings, desired, func(current *rbacv1.ClusterRoleBinding) { current.Subjects = desired.Subjects })
}

// objects is the client of one kind of object.
type objects[T metav1.Object] interface {
	Get(ctx context.Context, name string, options metav1.GetOptions) (T, error)
	Create(ctx context.Context, object T, options metav1.CreateOptions) (T, error)
	Update(ctx context.Context, object T, options metav1.UpdateOptions) (T, error)
}

// Upsert creates the object, or lets change bring the one there already up to date.
func Upsert[T metav1.Object](ctx context.Context, client objects[T], desired T, change func(current T)) error {
	current, err := client.Get(ctx, desired.GetName(), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		_, err = client.Create(ctx, desired, metav1.CreateOptions{})
		return err
	}
	if err != nil {
		return err
	}
	change(current)
	_, err = client.Update(ctx, current, metav1.UpdateOptions{})
	return err
}

// Amend writes the object of template's name, or template itself where there is none, as change leaves it. Nothing is
// written when change refuses it or leaves an object that is there as it was; when another writer was faster, change
// judges the object anew.
func Amend[T interface {
	metav1.Object
	runtime.Object
}](ctx context.Context, client objects[T], template T, change func(current T) error) error {
	writtenMeanwhile := func(err error) bool { return apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err) }
	return retry.OnError(retry.DefaultBackoff, writtenMeanwhile, func() error {
		current, err := client.Get(ctx, template.GetName(), metav1.GetOptions{})
		absent := apierrors.IsNotFound(err)
		if absent {
			current = template.DeepCopyObject().(T)
		} else if err != nil {
			return err
		}
		read := current.DeepCopyObject()
		if err := change(current); err != nil {
			return err
		}
		if absent {
			_, err = client.Create(ctx, current, metav1.CreateOptions{})
			return err
		}
		if equality.Semantic.DeepEqual(read, current) {
			return nil
		}
		_, err = client.Update(ctx, current, metav1.UpdateOptions{})
		return err
	})
}

// Tokens lists the component's token Secrets, the newest last.
func Tokens(ctx context.Context, kcp kubernetes.Interface, c Component) ([]corev1.Secret, error) {
	list, err := kcp.CoreV1().Secrets(c.Namespace).List(ctx, metav1.ListOptions{LabelSelector: LabelIdentity + "=" + c.Name})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(list.Items, func(a, b corev1.Secret) int {
		return cmp.Or(a.CreationTimestamp.Compare(b.CreationTimestamp.Time), cmp.Compare(a.Name, b.Name))
	})
	return list.Items, nil
}

// NewToken asks kcp for a new token of the component and waits until kcp has signed it.
func NewToken(ctx context.Context, kcp kubernetes.Interface, c Component) (*corev1.Secret, error) {
	return TokenSecret(ctx, kcp, c.ServiceAccount, metav1.ObjectMeta{
		GenerateName: c.ServiceAccount + "-token-", Namespace: c.Namespace, Labels: map[string]string{LabelIdentity: c.Name},
	})
}

// TokenSecret makes a long-lived token of the ServiceAccount, in a Secret that meta names, or takes the one that has
// the name already, and waits until it is filled.
func TokenSecret(ctx context.Context, cluster kubernetes.Interface, account string, meta metav1.ObjectMeta) (*corev1.Secret, error) {
	metav1.SetMetaDataAnnotation(&meta, corev1.ServiceAccountNameKey, account)
	secret := &corev1.Secret{ObjectMeta: meta, Type: corev1.SecretTypeServiceAccountToken}
	created, err := cluster.CoreV1().Secrets(meta.Namespace).Create(ctx, secret, metav1.CreateOptions{})
	if meta.Name != "" && apierrors.IsAlreadyExists(err) {
		return WaitToken(ctx, cluster, meta.Namespace, meta.Name)
	}
	if err != nil {
		return nil, fmt.Errorf("the token Secret of %s/%s: %w", meta.Namespace, account, err)
	}
	return WaitToken(ctx, cluster, meta.Namespace, created.Name)
}

// WaitToken waits until a cluster's token controller has put the token into a ServiceAccount token Secret.
func WaitToken(ctx context.Context, cluster kubernetes.Interface, namespace, name string) (*corev1.Secret, error) {
	var secret *corev1.Secret
	err := wait.PollUntilContextTimeout(ctx, time.Second, time.Minute, true, func(ctx context.Context) (filled bool, err error) {
		secret, err = cluster.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
		return err == nil && len(secret.Data[corev1.ServiceAccountTokenKey]) > 0, err
	})
	if err != nil {
		return nil, fmt.Errorf("the token controller has not filled %s/%s: %w", namespace, name, err)
	}
	return secret, nil
}

// Issue returns the component's credential: its newest token, or a new one when it has none.
func Issue(ctx context.Context, kcp kubernetes.Interface, c Component, server string, ca []byte) (*Credential, error) {
	if err := Ensure(ctx, kcp, c); err != nil {
		return nil, err
	}
	tokens, err := Tokens(ctx, kcp, c)
	if err != nil {
		return nil, err
	}
	var secret *corev1.Secret
	if len(tokens) > 0 {
		secret, err = WaitToken(ctx, kcp, c.Namespace, tokens[len(tokens)-1].Name)
	} else {
		secret, err = NewToken(ctx, kcp, c)
	}
	if err != nil {
		return nil, err
	}
	return credential(c, server, ca, secret)
}

// Rotate gives the component a new token. The older ones stay valid until Retire.
func Rotate(ctx context.Context, kcp kubernetes.Interface, c Component, server string, ca []byte) (*Credential, error) {
	if err := Ensure(ctx, kcp, c); err != nil {
		return nil, err
	}
	secret, err := NewToken(ctx, kcp, c)
	if err != nil {
		return nil, err
	}
	return credential(c, server, ca, secret)
}

// Retire deletes every token of the component but the one named keep; kcp stops accepting them at once.
func Retire(ctx context.Context, kcp kubernetes.Interface, c Component, keep string) ([]string, error) {
	tokens, err := Tokens(ctx, kcp, c)
	if err != nil {
		return nil, err
	}
	var retired []string
	for _, s := range tokens {
		if s.Name == keep {
			continue
		}
		if err := kcp.CoreV1().Secrets(c.Namespace).Delete(ctx, s.Name, metav1.DeleteOptions{}); err != nil && !apierrors.IsNotFound(err) {
			return retired, fmt.Errorf("delete %s/%s: %w", c.Namespace, s.Name, err)
		}
		retired = append(retired, s.Name)
	}
	return retired, nil
}

// TokenKubeconfig is a kubeconfig of one cluster at server, verified as serverName by ca, as user by token.
func TokenKubeconfig(cluster, server, serverName string, ca []byte, user, token string) *clientcmdapi.Config {
	config := clientcmdapi.NewConfig()
	config.Clusters[cluster] = &clientcmdapi.Cluster{Server: server, TLSServerName: serverName, CertificateAuthorityData: ca}
	config.AuthInfos[user] = &clientcmdapi.AuthInfo{Token: token}
	config.Contexts[cluster] = &clientcmdapi.Context{Cluster: cluster, AuthInfo: user}
	config.CurrentContext = cluster
	return config
}

func credential(c Component, server string, ca []byte, secret *corev1.Secret) (*Credential, error) {
	config := TokenKubeconfig("kcp", server, "", ca, c.Name, "")
	// The token is read from the file next to the kubeconfig and read again when it changes.
	config.AuthInfos[c.Name].TokenFile = TokenKey
	config.Contexts["kcp"].Namespace = c.Namespace
	kubeconfig, err := clientcmd.Write(*config)
	if err != nil {
		return nil, err
	}
	return &Credential{Kubeconfig: kubeconfig, Token: secret.Data[corev1.ServiceAccountTokenKey], Secret: secret.Name}, nil
}
