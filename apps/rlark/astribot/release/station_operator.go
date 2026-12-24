package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationops"
	"github.com/rlinf/rlark/astribot/station/memberclient"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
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

func BootstrapStationOperatorManagement(ctx context.Context, management dynamic.Interface, tree Tree) error {
	return applyStationOperator(ctx, management, tree, "station-operator-management", "management")
}

func applyStationOperator(ctx context.Context, client dynamic.Interface, tree Tree, file, location string) error {
	if tree.Files[file] == "" {
		return fmt.Errorf("the release archive must contain %s", file)
	}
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
	for _, file := range []string{"station-operator-member", "station-operator-admission", "station-operator-writer"} {
		if tree.Files[file] == "" {
			return fmt.Errorf("the release archive must contain %s", file)
		}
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
	if trusted.Insecure || !strings.HasPrefix(trusted.Host, "https://") || len(trusted.CAData) == 0 {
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
	if err := wait.PollUntilContextTimeout(ctx, 400*time.Millisecond, 15*time.Second, true, func(ctx context.Context) (bool, error) {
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
	}); err != nil {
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

func verifyOperatorWriter(ctx context.Context, client kubernetes.Interface) error {
	nodes := client.CoreV1().Nodes()
	robots, err := nodes.List(ctx, metav1.ListOptions{
		Limit: 1, LabelSelector: "rlark.io/robot-model=s1u,rlark.io/robot-holder!=vendor",
	})
	if err != nil {
		return err
	}
	var target *corev1.Node
	if len(robots.Items) == 1 && robots.Items[0].DeletionTimestamp == nil {
		target = &robots.Items[0]
	} else {
		list, err := nodes.List(ctx, metav1.ListOptions{Limit: 1})
		if err != nil {
			return err
		}
		if len(list.Items) != 1 {
			return errors.New("no Node is available for the admission check")
		}
		target = &list.Items[0]
	}
	dryRun := metav1.PatchOptions{DryRun: []string{metav1.DryRunAll}}
	// A deliberately forbidden metadata change exercises actual admission.
	patch := []byte(`{"metadata":{"annotations":{"station.rlark.io/release-admission-probe":"deny"}}}`)
	_, err = nodes.Patch(ctx, target.Name, types.MergePatchType, patch, dryRun)
	if err == nil || (!apierrors.IsInvalid(err) && !apierrors.IsForbidden(err)) || !strings.Contains(err.Error(), operatorPolicyName) {
		return errors.New("the station writer policy did not reject the dry-run protected-field update")
	}
	if target.Labels["rlark.io/robot-model"] == "s1u" && target.Labels["rlark.io/robot-holder"] != "vendor" && target.DeletionTimestamp == nil {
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
	}
	return nil
}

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
	secrets := management.CoreV1().Secrets("station-operator-" + role + "-credentials")
	name := memberclient.SecretName(cluster)
	return retry.OnError(retry.DefaultBackoff, func(err error) bool {
		return apierrors.IsAlreadyExists(err) || apierrors.IsConflict(err)
	}, func() error {
		current, err := secrets.Get(ctx, name, metav1.GetOptions{})
		create := apierrors.IsNotFound(err)
		if create {
			current = &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name,
				Annotations: map[string]string{memberclient.ClusterIDAnnotation: cluster}}}
		} else if err != nil {
			return err
		} else if current.Annotations[memberclient.ClusterIDAnnotation] != cluster {
			return errors.New("refusing to replace a credential with different ownership")
		}
		current.Data = map[string][]byte{
			"kubeconfig": data, "service-account-name": []byte(role), "service-account-namespace": []byte(operatorNS),
			"service-account-uid": []byte(account.UID), "audience": []byte("kubernetes-service-account"),
		}
		if create {
			_, err = secrets.Create(ctx, current, metav1.CreateOptions{})
		} else {
			_, err = secrets.Update(ctx, current, metav1.UpdateOptions{})
		}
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

// SetStationOperatorScope creates the scope once. Repeating the same request is safe.
func SetStationOperatorScope(ctx context.Context, management dynamic.Interface, core kubernetes.Interface, all bool, ids []string) error {
	if all == (len(ids) != 0) {
		return errors.New("choose --all or one or more --member flags")
	}
	members := make(map[string]string, len(ids))
	for _, id := range ids {
		if _, duplicate := members[id]; duplicate {
			return fmt.Errorf("duplicate station operator member %q", id)
		}
		cluster, err := readCluster(ctx, management, id)
		if err != nil {
			return fmt.Errorf("read station operator member %q: %w", id, err)
		}
		if cluster.Spec.Delisted || cluster.DeletionTimestamp != nil {
			return fmt.Errorf("station operator member %q must be an active registration", id)
		}
		members[id] = string(cluster.UID)
	}
	record, err := stationops.ScopeRecord(all, members)
	if err != nil {
		return err
	}
	store := core.CoreV1().ConfigMaps(stationops.ScopeNamespace)
	if _, err := store.Create(ctx, record, metav1.CreateOptions{}); !apierrors.IsAlreadyExists(err) {
		return err
	}
	existing, err := store.Get(ctx, stationops.ScopeName, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if existing.DeletionTimestamp == nil && existing.Immutable != nil && *existing.Immutable && maps.Equal(existing.Data, record.Data) {
		return nil
	}
	return errors.New("station operator scope already differs; disable IAM and stop the companion services before replacing it")
}

func verifyStationOperatorMembers(ctx context.Context, management dynamic.Interface, core kubernetes.Interface) error {
	scope, err := stationops.ReadMemberScope(ctx, core.CoreV1().ConfigMaps(stationops.ScopeNamespace))
	if err != nil {
		return err
	}
	clusters, err := list[rlark.Cluster](ctx, management.Resource(stationidentity.RLarkClusterGVR))
	if err != nil {
		return err
	}
	var active []string
	delisted := 0
	for name, cluster := range clusters {
		switch {
		case cluster.DeletionTimestamp != nil || !scope.Allows(name, string(cluster.UID)):
		case cluster.Spec.Delisted: // the station operator's services leave it out, as a release does
			delisted++
		default:
			active = append(active, name)
		}
	}
	if count := scope.SelectedCount(); count != 0 && len(active)+delisted != count {
		return errors.New("a selected station operator member is missing or replaced")
	}
	if len(active) == 0 {
		return errors.New("station operator preflight found no active members")
	}
	sort.Strings(active)
	for _, cluster := range active {
		for _, role := range operatorRoles {
			secret, err := core.CoreV1().Secrets("station-operator-"+role+"-credentials").Get(ctx, memberclient.SecretName(cluster), metav1.GetOptions{})
			if err != nil {
				return fmt.Errorf("cluster %s %s: %w", cluster, role, err)
			}
			if secret.Annotations[memberclient.ClusterIDAnnotation] != cluster ||
				string(secret.Data["service-account-name"]) != role ||
				string(secret.Data["service-account-namespace"]) != operatorNS || len(secret.Data["service-account-uid"]) == 0 {
				return fmt.Errorf("cluster %s %s: invalid credential ownership", cluster, role)
			}
			config, err := clientcmd.RESTConfigFromKubeConfig(secret.Data["kubeconfig"])
			if err != nil || config.Insecure || !strings.HasPrefix(config.Host, "https://") || len(config.CAData) == 0 {
				return fmt.Errorf("cluster %s %s: invalid dedicated kubeconfig", cluster, role)
			}
			config.Timeout = 8 * time.Second
			member, err := kubernetes.NewForConfig(config)
			if err != nil {
				return err
			}
			if err := operatorVerifiers[role](ctx, member); err != nil {
				return fmt.Errorf("cluster %s %s: %w", cluster, role, err)
			}
		}
	}
	return nil
}
