package release

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationops"
	"github.com/rlinf/rlark/astribot/station/memberclient"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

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

// verifyStationOperatorMembers verifies both of the station operator's credentials for every member of its scope.
func verifyStationOperatorMembers(ctx context.Context, management dynamic.Interface, core kubernetes.Interface) error {
	members, err := operatorMembers(ctx, management, core)
	if err != nil {
		return err
	}
	for _, cluster := range members {
		for _, role := range operatorRoles {
			if err := verifyOperatorCredential(ctx, core, cluster, role); err != nil {
				return err
			}
		}
	}
	return nil
}

// operatorMembers are the members of the station operator's scope, sorted, but the delisted ones, which its services
// leave out as a release does. One selected that is missing or was replaced by another of its name is an error.
func operatorMembers(ctx context.Context, management dynamic.Interface, core kubernetes.Interface) ([]string, error) {
	scope, err := stationops.ReadMemberScope(ctx, core.CoreV1().ConfigMaps(stationops.ScopeNamespace))
	if err != nil {
		return nil, err
	}
	clusters, err := list[rlark.Cluster](ctx, management.Resource(clusterGVR))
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

// verifyOperatorCredential checks that the kept credential is the cluster's and the role's, and holds exactly the
// role's permissions there.
func verifyOperatorCredential(ctx context.Context, core kubernetes.Interface, cluster, role string) error {
	secret, err := core.CoreV1().Secrets(operatorCredentials(role)).Get(ctx, memberclient.SecretName(cluster), metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("cluster %s %s: %w", cluster, role, err)
	}
	ofTheRole := string(secret.Data["service-account-name"]) == role &&
		string(secret.Data["service-account-namespace"]) == operatorNS && len(secret.Data["service-account-uid"]) != 0
	if !ofTheRole || secret.Annotations[memberclient.ClusterIDAnnotation] != cluster {
		return fmt.Errorf("cluster %s %s: invalid credential ownership", cluster, role)
	}
	config, err := clientcmd.RESTConfigFromKubeConfig(secret.Data["kubeconfig"])
	if err != nil || !verifiesServer(config) {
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
	return nil
}
