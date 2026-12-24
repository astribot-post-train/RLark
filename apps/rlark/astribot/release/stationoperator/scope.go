package stationoperator

import (
	"context"
	"errors"
	"fmt"
	"maps"

	"github.com/rlinf/rlark/apps/rlark/astribot/identity"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/observe"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationops"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/utils/ptr"
)

// SetScope creates the scope once. Repeating the same request is safe.
func SetScope(ctx context.Context, management dynamic.Interface, core kubernetes.Interface, all bool, ids []string) error {
	if all == (len(ids) != 0) {
		return errors.New("choose --all or one or more --member flags")
	}
	members := make(map[string]string, len(ids))
	for _, id := range ids {
		if _, duplicate := members[id]; duplicate {
			return fmt.Errorf("duplicate station operator member %q", id)
		}
		cluster, err := observe.ReadCluster(ctx, management, id)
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
	store := core.CoreV1().ConfigMaps(identity.StationOperatorNamespace)
	if _, err := store.Create(ctx, record, metav1.CreateOptions{}); !apierrors.IsAlreadyExists(err) {
		return err
	}
	existing, err := store.Get(ctx, stationops.ScopeName, metav1.GetOptions{})
	if err != nil {
		return err
	}
	if existing.DeletionTimestamp == nil && ptr.Deref(existing.Immutable, false) && maps.Equal(existing.Data, record.Data) {
		return nil
	}
	return errors.New("station operator scope already differs; disable IAM and stop the companion services before replacing it")
}
