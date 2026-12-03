package stationops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
)

const ScopeNamespace = "station-operator"
const ScopeName = "station-operator-scope"

// MemberScope authorizes all active members or a fixed set of registrations.
// Scoped registrations bind a cluster's name to its management object UID.
type MemberScope struct {
	all     bool
	members map[string]string
}

func (s MemberScope) Allows(clusterID, uid string) bool {
	return s.all || (uid != "" && s.members[clusterID] == uid)
}

func (s MemberScope) SelectedCount() int { return len(s.members) }

func scopeFromData(data map[string]string) (MemberScope, error) {
	switch data["mode"] {
	case "all":
		if data["members"] == "" && len(data) == 1 {
			return MemberScope{all: true}, nil
		}
	case "selected":
		var members map[string]string
		if len(data) == 2 && json.Unmarshal([]byte(data["members"]), &members) == nil && len(members) != 0 {
			for id, uid := range members {
				if len(validation.IsDNS1123Subdomain(id)) != 0 || uid == "" {
					return MemberScope{}, errors.New("station operator scope contains an invalid cluster registration")
				}
			}
			return MemberScope{members: members}, nil
		}
	}
	return MemberScope{}, errors.New("station operator scope requires all mode or a nonempty selected member list")
}

// ScopeRecord creates the immutable record consumed by the release and both services.
func ScopeRecord(all bool, members map[string]string) (*corev1.ConfigMap, error) {
	data := map[string]string{"mode": "all"}
	if !all || len(members) != 0 {
		if all {
			return nil, errors.New("all mode cannot specify selected members")
		}
		encoded, err := json.Marshal(members)
		if err != nil {
			return nil, err
		}
		data = map[string]string{"mode": "selected", "members": string(encoded)}
	}
	if _, err := scopeFromData(data); err != nil {
		return nil, err
	}
	immutable := true
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: ScopeName, Namespace: ScopeNamespace},
		Data:       data, Immutable: &immutable,
	}, nil
}

func ReadMemberScope(ctx context.Context, configs coreclient.ConfigMapInterface) (MemberScope, error) {
	if configs == nil {
		return MemberScope{}, errors.New("station operator scope store unavailable")
	}
	record, err := configs.Get(ctx, ScopeName, metav1.GetOptions{})
	if err != nil {
		return MemberScope{}, fmt.Errorf("read station operator scope: %w", err)
	}
	if record.Immutable == nil || !*record.Immutable || record.DeletionTimestamp != nil {
		return MemberScope{}, errors.New("station operator scope must be immutable and active")
	}
	return scopeFromData(record.Data)
}
