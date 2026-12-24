package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/astribot/station/memberclient"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/util/retry"
)

const operatorNS = "station-operator"
const operatorPolicyName = "station-operator-node-intents"

// operatorRoles are the station operator's identities in each member, and operatorVerifiers what proves each holds
// exactly its permissions there.
var (
	operatorRoles     = []string{"reader", "writer"}
	operatorVerifiers = map[string]func(context.Context, kubernetes.Interface) error{"reader": verifyOperatorReader, "writer": verifyOperatorWriter}
)

// operatorCredentials is the management plane's namespace of the credentials of a role.
func operatorCredentials(role string) string { return "station-operator-" + role + "-credentials" }

func BootstrapStationOperatorManagement(ctx context.Context, management dynamic.Interface, tree Tree) error {
	const file = "station-operator-management"
	if err := requireFiles(tree, file); err != nil {
		return err
	}
	return applyStationOperator(ctx, management, tree, file, "management")
}

// requireFiles refuses a tree without one of the files before anything of it is written: an absent file states no
// objects, and applying it would pass as done.
func requireFiles(tree Tree, files ...string) error {
	for _, file := range files {
		if tree.Files[file] == "" {
			return fmt.Errorf("the release archive must contain %s", file)
		}
	}
	return nil
}

func applyStationOperator(ctx context.Context, client dynamic.Interface, tree Tree, file, location string) error {
	definitions, err := ParseDefinitions(file, []byte(tree.Files[file]))
	if err != nil {
		return err
	}
	return applyDefinitions(ctx, client, definitions, location, nil)
}

// BootstrapStationOperatorMember prepares policy before issuing any writer
// credential. The existing release credential identifies the expected cluster.
func BootstrapStationOperatorMember(ctx context.Context, inventory dynamic.Interface, management kubernetes.Interface, cluster string, admin *rest.Config, tree Tree) error {
	trusted, err := verifyMemberIdentity(ctx, inventory, management, cluster, admin)
	if err != nil {
		return err
	}
	if err := requireFiles(tree, "station-operator-member", "station-operator-admission", "station-operator-writer"); err != nil {
		return err
	}
	member, err := kubernetes.NewForConfig(admin)
	if err != nil {
		return err
	}
	if err := applyOperatorPolicy(ctx, member, admin, cluster, tree); err != nil {
		return err
	}
	for _, role := range operatorRoles {
		if err := publishOperatorCredential(ctx, member, management, trusted, cluster, role); err != nil {
			return fmt.Errorf("cluster %s %s identity: %w", cluster, role, err)
		}
	}
	return nil
}

// verifyMemberIdentity checks that admin reaches the cluster the release's own credential for it does, an active
// registered member, and returns that credential's config.
func verifyMemberIdentity(ctx context.Context, inventory dynamic.Interface, management kubernetes.Interface, cluster string, admin *rest.Config) (*rest.Config, error) {
	registered, err := readCluster(ctx, inventory, cluster)
	if err != nil {
		return nil, err
	}
	if registered.Spec.Delisted || registered.DeletionTimestamp != nil {
		return nil, errors.New("station operator credentials require an active registered member")
	}
	reg, err := management.CoreV1().Secrets(CredentialNamespace).Get(ctx, CredentialName(cluster), metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	if reg.Labels[ClusterLabel] != cluster {
		return nil, errors.New("member release credential ownership does not match the requested cluster")
	}
	trusted, err := clientcmd.RESTConfigFromKubeConfig(reg.Data[credentialKey])
	if err != nil {
		return nil, err
	}
	if !verifiesServer(trusted) {
		return nil, errors.New("registered member credential requires HTTPS with an explicit CA")
	}
	var uids []types.UID
	for _, config := range []*rest.Config{trusted, admin} {
		client, err := kubernetes.NewForConfig(config)
		if err != nil {
			return nil, err
		}
		namespace, err := client.CoreV1().Namespaces().Get(ctx, "kube-system", metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		uids = append(uids, namespace.UID)
	}
	if uids[0] != uids[1] {
		return nil, errors.New("administrator kubeconfig is for a different member cluster")
	}
	return trusted, nil
}

// verifiesServer: the config reaches a member over HTTPS and verifies it by the CA it states.
func verifiesServer(config *rest.Config) bool {
	return !config.Insecure && strings.HasPrefix(config.Host, "https://") && len(config.CAData) != 0
}

// applyOperatorPolicy writes the member RBAC and admission policy, and grants the writer only once the policy is
// type-checked and a dry run as the writer shows it enforced.
func applyOperatorPolicy(ctx context.Context, member kubernetes.Interface, admin *rest.Config, cluster string, tree Tree) error {
	definitions, err := dynamic.NewForConfig(admin)
	if err != nil {
		return err
	}
	for _, file := range []string{"station-operator-member", "station-operator-admission"} {
		if err := applyStationOperator(ctx, definitions, tree, file, cluster); err != nil {
			return err
		}
	}
	if err := waitForPolicyTypeCheck(ctx, member); err != nil {
		return fmt.Errorf("cluster %s: station writer grant requires a type-checked policy: %w", cluster, err)
	}
	if err := applyStationOperator(ctx, definitions, tree, "station-operator-writer", cluster); err != nil {
		return err
	}
	writer := rest.CopyConfig(admin)
	writer.Impersonate = rest.ImpersonationConfig{
		UserName: "system:serviceaccount:" + operatorNS + ":writer",
		Groups:   []string{"system:serviceaccounts", "system:serviceaccounts:" + operatorNS, "system:authenticated"},
	}
	probe, err := kubernetes.NewForConfig(writer)
	if err != nil {
		return err
	}
	var verifyErr error
	if err := wait.PollUntilContextTimeout(ctx, 400*time.Millisecond, 12*time.Second, true, func(ctx context.Context) (bool, error) {
		verifyErr = verifyOperatorWriter(ctx, probe)
		return verifyErr == nil, nil
	}); err != nil {
		return fmt.Errorf("cluster %s: credentials were not published: %w", cluster, errors.Join(err, verifyErr))
	}
	return nil
}

// waitForPolicyTypeCheck waits until the member's API server has type-checked the policy as it is, without a warning.
func waitForPolicyTypeCheck(ctx context.Context, member kubernetes.Interface) error {
	return wait.PollUntilContextTimeout(ctx, 400*time.Millisecond, 15*time.Second, true, func(ctx context.Context) (bool, error) {
		policy, err := member.AdmissionregistrationV1().ValidatingAdmissionPolicies().Get(ctx, operatorPolicyName, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		if policy.Status.TypeChecking == nil || policy.Status.ObservedGeneration != policy.Generation {
			return false, nil
		}
		if len(policy.Status.TypeChecking.ExpressionWarnings) != 0 {
			return false, fmt.Errorf("station writer policy type checking reported warnings: %v", policy.Status.TypeChecking.ExpressionWarnings)
		}
		return true, nil
	})
}

// verifyOperatorWriter shows by dry runs that the policy holds the writer back from a field that is not its own and,
// where the cluster has a robot it may write to, lets its own through.
func verifyOperatorWriter(ctx context.Context, client kubernetes.Interface) error {
	nodes := client.CoreV1().Nodes()
	target, err := operatorProbeNode(ctx, nodes)
	if err != nil {
		return err
	}
	dryRun := metav1.PatchOptions{DryRun: []string{metav1.DryRunAll}}
	// A deliberately forbidden metadata change exercises actual admission.
	patch := []byte(`{"metadata":{"annotations":{"station.rlark.io/release-admission-probe":"deny"}}}`)
	_, err = nodes.Patch(ctx, target.Name, types.MergePatchType, patch, dryRun)
	refused := apierrors.IsInvalid(err) || apierrors.IsForbidden(err)
	if !refused || !strings.Contains(err.Error(), operatorPolicyName) {
		return errors.New("the station writer policy did not reject the dry-run protected-field update")
	}
	writable := target.Labels["rlark.io/robot-model"] == "s1u" && target.Labels["rlark.io/robot-holder"] != "vendor" && target.DeletionTimestamp == nil
	if !writable {
		return nil
	}
	// A revocation-only label exercises the permitted field and UID checks.
	// The API server must leave the real Node unchanged even on success.
	fields := map[string]any{"metadata": map[string]any{"uid": target.UID,
		"labels": map[string]string{"station.rlark.io/operator-command-hold": "release-probe.1000000000000.0",
			"station.rlark.io/operator-command-hold-uid": string(target.UID)}}}
	value, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	if _, err := nodes.Patch(ctx, target.Name, types.MergePatchType, value, dryRun); err != nil {
		return fmt.Errorf("the station writer policy rejected a dry-run UID-bound intent: %w", err)
	}
	return nil
}

// operatorProbeNode is a robot the writer may write to, or any Node of a cluster that shows none.
func operatorProbeNode(ctx context.Context, nodes corev1client.NodeInterface) (corev1.Node, error) {
	robots, err := nodes.List(ctx, metav1.ListOptions{
		Limit: 1, LabelSelector: "rlark.io/robot-model=s1u,rlark.io/robot-holder!=vendor",
	})
	if err != nil {
		return corev1.Node{}, err
	}
	if len(robots.Items) == 1 && robots.Items[0].DeletionTimestamp == nil {
		return robots.Items[0], nil
	}
	list, err := nodes.List(ctx, metav1.ListOptions{Limit: 1})
	if err != nil {
		return corev1.Node{}, err
	}
	if len(list.Items) != 1 {
		return corev1.Node{}, errors.New("no Node is available for the admission check")
	}
	return list.Items[0], nil
}

// publishOperatorCredential keeps a role's token in a member as its kubeconfig in the management plane, once the
// role proves through it to hold exactly its permissions.
func publishOperatorCredential(ctx context.Context, member, management kubernetes.Interface, trusted *rest.Config, cluster, role string) error {
	component := identity.Component{Name: "station-operator-" + role, Namespace: operatorNS, ServiceAccount: role}
	account, err := member.CoreV1().ServiceAccounts(operatorNS).Get(ctx, role, metav1.GetOptions{})
	if err != nil {
		return err
	}
	token, err := operatorToken(ctx, member, component, account)
	if err != nil {
		return err
	}
	config := kubeconfigFor(cluster, trusted.Host, trusted.ServerName, trusted.CAData, role, string(token.Data[identity.TokenKey]))
	clientConfig, err := clientcmd.NewDefaultClientConfig(*config, nil).ClientConfig()
	if err != nil {
		return err
	}
	actual, err := kubernetes.NewForConfig(clientConfig)
	if err != nil {
		return err
	}
	if err := operatorVerifiers[role](ctx, actual); err != nil {
		return err
	}

	data, err := clientcmd.Write(*config)
	if err != nil {
		return err
	}
	return writeOperatorCredential(ctx, management, cluster, role, map[string][]byte{
		"kubeconfig": data, "service-account-name": []byte(role), "service-account-namespace": []byte(operatorNS),
		"service-account-uid": []byte(account.UID), "audience": []byte("kubernetes-service-account"),
	})
}

// writeOperatorCredential writes the credential's Secret, but never over one of another cluster.
func writeOperatorCredential(ctx context.Context, management kubernetes.Interface, cluster, role string, data map[string][]byte) error {
	secrets := management.CoreV1().Secrets(operatorCredentials(role))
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

// operatorToken is the newest token Secret of the role's current ServiceAccount, or a new one.
func operatorToken(ctx context.Context, member kubernetes.Interface, component identity.Component, account *corev1.ServiceAccount) (*corev1.Secret, error) {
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

func verifyOperatorReader(ctx context.Context, client kubernetes.Interface) error {
	nodes := client.CoreV1().Nodes()
	list, err := nodes.List(ctx, metav1.ListOptions{Limit: 1})
	if err != nil {
		return err
	}
	if len(list.Items) != 1 {
		return errors.New("no Node is available for the reader check")
	}
	_, err = nodes.Patch(ctx, list.Items[0].Name, types.MergePatchType, []byte("{}"), metav1.PatchOptions{DryRun: []string{metav1.DryRunAll}})
	if !apierrors.IsForbidden(err) {
		return errors.New("the station reader must not have permission to patch Nodes")
	}
	return nil
}
