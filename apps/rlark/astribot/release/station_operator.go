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

	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationmember"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationops"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	"k8s.io/client-go/util/retry"
)

const operatorNS = "station-operator"
const operatorPolicyName = "station-operator-node-intents"

func BootstrapStationOperatorManagement(ctx context.Context, management dynamic.Interface, tree Tree) error {
	return applyStationOperator(ctx, management, tree, "station-operator-management", "management")
}

func applyStationOperator(ctx context.Context, client dynamic.Interface, tree Tree, file, location string) error {
	if tree.Commit == "" || tree.Files[file] == "" {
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
	registeredCluster, err := inventory.Resource(clusterGVR).Get(ctx, cluster, metav1.GetOptions{})
	if err != nil {
		return err
	}
	delisted, _, err := unstructured.NestedBool(registeredCluster.Object, "spec", "delisted")
	if err != nil || delisted || registeredCluster.GetDeletionTimestamp() != nil {
		return errors.New("station operator credentials require an active registered member")
	}
	reg, err := management.CoreV1().Secrets(CredentialNamespace).Get(ctx, CredentialName(cluster), metav1.GetOptions{})
	if err != nil {
		return err
	}
	if reg.Labels[ClusterLabel] != cluster {
		return errors.New("member release credential ownership does not match the requested cluster")
	}
	trusted, err := clientcmd.RESTConfigFromKubeConfig(reg.Data[credentialKey])
	if err != nil {
		return err
	}
	if trusted.Insecure || !strings.HasPrefix(trusted.Host, "https://") || len(trusted.CAData) == 0 {
		return errors.New("registered member credential requires HTTPS with an explicit CA")
	}
	member, err := kubernetes.NewForConfig(admin)
	if err != nil {
		return err
	}
	registered, err := kubernetes.NewForConfig(trusted)
	if err != nil {
		return err
	}
	expected, err := registered.CoreV1().Namespaces().Get(ctx, "kube-system", metav1.GetOptions{})
	if err != nil {
		return err
	}
	actual, err := member.CoreV1().Namespaces().Get(ctx, "kube-system", metav1.GetOptions{})
	if err != nil {
		return err
	}
	if expected.UID == "" || expected.UID != actual.UID {
		return errors.New("administrator kubeconfig is for a different member cluster")
	}

	for _, file := range []string{"station-operator-member", "station-operator-admission", "station-operator-writer"} {
		if tree.Files[file] == "" {
			return fmt.Errorf("the release archive must contain %s", file)
		}
	}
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

	for _, role := range []string{"reader", "writer"} {
		if err := publishOperatorCredential(ctx, member, management, trusted, cluster, role); err != nil {
			return fmt.Errorf("cluster %s %s identity: %w", cluster, role, err)
		}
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
	tokens, err := identity.Tokens(ctx, member, component)
	if err != nil {
		return err
	}
	var token *corev1.Secret
	for i := len(tokens) - 1; i >= 0; i-- {
		item := &tokens[i]
		if item.Type == corev1.SecretTypeServiceAccountToken &&
			item.Annotations[corev1.ServiceAccountNameKey] == role &&
			item.Annotations[corev1.ServiceAccountUIDKey] == string(account.UID) && len(item.Data[identity.TokenKey]) != 0 {
			token = item
			break
		}
	}
	if token == nil {
		token, err = identity.NewToken(ctx, member, component)
		if err != nil {
			return err
		}
	}
	config := clientcmdapi.NewConfig()
	config.Clusters[cluster] = &clientcmdapi.Cluster{Server: trusted.Host, TLSServerName: trusted.ServerName, CertificateAuthorityData: trusted.CAData}
	config.AuthInfos[role] = &clientcmdapi.AuthInfo{Token: string(token.Data[identity.TokenKey])}
	config.Contexts[cluster] = &clientcmdapi.Context{Cluster: cluster, AuthInfo: role}
	config.CurrentContext = cluster
	clientConfig, err := clientcmd.NewDefaultClientConfig(*config, nil).ClientConfig()
	if err != nil {
		return err
	}
	actual, err := kubernetes.NewForConfig(clientConfig)
	if err != nil {
		return err
	}
	if role == "writer" {
		if err := verifyOperatorWriter(ctx, actual); err != nil {
			return err
		}
	} else if err := verifyOperatorReader(ctx, actual); err != nil {
		return err
	}

	data, err := clientcmd.Write(*config)
	if err != nil {
		return err
	}
	secrets := management.CoreV1().Secrets("station-operator-" + role + "-credentials")
	name := stationmember.SecretName(cluster)
	return retry.OnError(retry.DefaultBackoff, func(err error) bool {
		return apierrors.IsAlreadyExists(err) || apierrors.IsConflict(err)
	}, func() error {
		current, err := secrets.Get(ctx, name, metav1.GetOptions{})
		create := apierrors.IsNotFound(err)
		if create {
			current = &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name,
				Annotations: map[string]string{"station.rlark.io/cluster-id": cluster}}}
		} else if err != nil {
			return err
		} else if current.Annotations["station.rlark.io/cluster-id"] != cluster {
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
		cluster, err := management.Resource(clusterGVR).Get(ctx, id, metav1.GetOptions{})
		if err != nil {
			return fmt.Errorf("read station operator member %q: %w", id, err)
		}
		delisted, _, err := unstructured.NestedBool(cluster.Object, "spec", "delisted")
		if err != nil || delisted || cluster.GetDeletionTimestamp() != nil || cluster.GetUID() == "" {
			return fmt.Errorf("station operator member %q must be an active registration", id)
		}
		members[id] = string(cluster.GetUID())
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
	clusters, err := management.Resource(clusterGVR).List(ctx, metav1.ListOptions{})
	if err != nil {
		return err
	}
	if clusters.GetContinue() != "" {
		return errors.New("station operator preflight received an incomplete membership list")
	}
	var active []string
	for i := range clusters.Items {
		item := &clusters.Items[i]
		delisted, _, err := unstructured.NestedBool(item.Object, "spec", "delisted")
		if err != nil {
			return err
		}
		if !delisted && item.GetDeletionTimestamp() == nil && scope.Allows(item.GetName(), string(item.GetUID())) {
			active = append(active, item.GetName())
		}
	}
	if count := scope.SelectedCount(); count != 0 && len(active) != count {
		return errors.New("a selected station operator member is missing, delisted or replaced")
	}
	if len(active) == 0 {
		return errors.New("station operator preflight found no active members")
	}
	sort.Strings(active)
	for _, cluster := range active {
		for _, role := range []string{"reader", "writer"} {
			secret, err := core.CoreV1().Secrets("station-operator-"+role+"-credentials").Get(ctx, stationmember.SecretName(cluster), metav1.GetOptions{})
			if err != nil {
				return fmt.Errorf("cluster %s %s: %w", cluster, role, err)
			}
			if secret.Annotations["station.rlark.io/cluster-id"] != cluster ||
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
			verify := verifyOperatorReader
			if role == "writer" {
				verify = verifyOperatorWriter
			}
			if err := verify(ctx, member); err != nil {
				return fmt.Errorf("cluster %s %s: %w", cluster, role, err)
			}
		}
	}
	return nil
}
