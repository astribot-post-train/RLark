package stationoperator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/release/observe"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationops"
	"github.com/rlinf/rlark/astribot/station/memberclient"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	corev1client "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// roles are the station operator's identities in each member, and verifiers what proves each holds
// exactly its permissions there.
var (
	roles     = []string{"reader", "writer"}
	verifiers = map[string]func(context.Context, kubernetes.Interface) error{"reader": verifyReader, "writer": verifyWriter}
)

// VerifyMembers verifies both of the station operator's credentials for every member of its scope.
func VerifyMembers(ctx context.Context, management dynamic.Interface, core kubernetes.Interface) error {
	members, err := scopeMembers(ctx, management, core)
	if err != nil {
		return err
	}
	for _, cluster := range members {
		for _, role := range roles {
			if err := verifyCredential(ctx, core, cluster, role); err != nil {
				return err
			}
		}
	}
	return nil
}

// scopeMembers are the members of the station operator's scope, sorted, but the delisted ones, which its services
// leave out as a release does. One selected that is missing or was replaced by another of its name is an error.
func scopeMembers(ctx context.Context, management dynamic.Interface, core kubernetes.Interface) ([]string, error) {
	scope, err := stationops.ReadMemberScope(ctx, core.CoreV1().ConfigMaps(stationops.ScopeNamespace))
	if err != nil {
		return nil, err
	}
	clusters, err := observe.Clusters(ctx, management)
	if err != nil {
		return nil, err
	}
	var active []string
	delisted := 0
	for _, name := range slices.Sorted(maps.Keys(clusters)) {
		cluster := clusters[name]
		switch {
		case cluster.DeletionTimestamp != nil || !scope.Allows(name, string(cluster.UID)):
		case cluster.Spec.Delisted:
			delisted++
		default:
			active = append(active, name)
		}
	}
	if count := scope.SelectedCount(); count != 0 && len(active)+delisted != count {
		return nil, errors.New("a selected station operator member is missing or replaced")
	}
	if len(active) == 0 {
		return nil, errors.New("station operator preflight found no active members")
	}
	return active, nil
}

// verifyCredential checks that the kept credential is the cluster's and the role's, and holds exactly the
// role's permissions there.
func verifyCredential(ctx context.Context, core kubernetes.Interface, cluster, role string) error {
	secret, err := core.CoreV1().Secrets(credentialNamespace(role)).Get(ctx, memberclient.SecretName(cluster), metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("cluster %s %s: %w", cluster, role, err)
	}
	ofTheRole := string(secret.Data["service-account-name"]) == role &&
		string(secret.Data["service-account-namespace"]) == accountNamespace && len(secret.Data["service-account-uid"]) != 0
	if !ofTheRole || secret.Annotations[memberclient.ClusterIDAnnotation] != cluster {
		return fmt.Errorf("cluster %s %s: invalid credential ownership", cluster, role)
	}
	config, err := clientcmd.RESTConfigFromKubeConfig(secret.Data[memberclient.KubeconfigKey])
	if err != nil || !verifiesServer(config) {
		return fmt.Errorf("cluster %s %s: invalid dedicated kubeconfig", cluster, role)
	}
	config.Timeout = 8 * time.Second
	member, err := kubernetes.NewForConfig(config)
	if err != nil {
		return err
	}
	if err := verifiers[role](ctx, member); err != nil {
		return fmt.Errorf("cluster %s %s: %w", cluster, role, err)
	}
	return nil
}

// verifiesServer: the config reaches a member over HTTPS and verifies it by the CA it states.
func verifiesServer(config *rest.Config) bool {
	return !config.Insecure && strings.HasPrefix(config.Host, "https://") && len(config.CAData) != 0
}

// verifyWriter shows by dry runs that the policy holds the writer back from a field that is not its own and,
// where the cluster has a robot it may write to, lets its own through.
func verifyWriter(ctx context.Context, client kubernetes.Interface) error {
	nodes := client.CoreV1().Nodes()
	target, err := probeNode(ctx, nodes)
	if err != nil {
		return err
	}
	dryRun := metav1.PatchOptions{DryRun: []string{metav1.DryRunAll}}
	// A deliberately forbidden metadata change exercises actual admission.
	patch := []byte(`{"metadata":{"annotations":{"station.rlark.io/release-admission-probe":"deny"}}}`)
	_, err = nodes.Patch(ctx, target.Name, types.MergePatchType, patch, dryRun)
	refused := apierrors.IsInvalid(err) || apierrors.IsForbidden(err)
	if !refused || !strings.Contains(err.Error(), policyName) {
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

// probeNode is a robot the writer may write to, or any Node of a cluster that shows none.
func probeNode(ctx context.Context, nodes corev1client.NodeInterface) (corev1.Node, error) {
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

// verifyReader shows that the reader reads the cluster's Nodes and may not patch them.
func verifyReader(ctx context.Context, client kubernetes.Interface) error {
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
