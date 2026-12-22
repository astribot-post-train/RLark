package controller

import (
	"context"
	"encoding/base64"
	"strings"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	relayTokenNamespace = "default"
	relayTokenPrefix    = "station-relay-token-"
)

func relayTokenName(site string) string { return relayTokenPrefix + site }

func validRelayToken(value []byte) bool {
	decoded, err := base64.StdEncoding.DecodeString(string(value))
	return err == nil && len(decoded) == 32 && base64.StdEncoding.EncodeToString(decoded) == string(value)
}

// gatewayRelayCondition reads one high-entropy token per discovery-enabled site.
// The token is never put in status or error text, and only a document level
// that explicitly supports it receives the value.
func (r *NetworkReconciler) gatewayRelayCondition(ctx context.Context, spec stationv1alpha1.SiteNetworkSpec) (metav1.Condition, bool) {
	enabled := false
	var missing, invalid, unreadable []string
	for _, site := range spec.Sites {
		if site.Discovery == nil || !site.Discovery.Enabled {
			continue
		}
		enabled = true
		secret := &corev1.Secret{}
		name := relayTokenName(site.Name)
		if err := r.reader.Get(ctx, types.NamespacedName{Namespace: relayTokenNamespace, Name: name}, secret); apierrors.IsNotFound(err) {
			missing = append(missing, name)
		} else if err != nil {
			unreadable = append(unreadable, name)
		} else if !validRelayToken(secret.Data["token"]) {
			invalid = append(invalid, name)
		}
	}
	if !enabled {
		return metav1.Condition{}, false
	}
	condition := metav1.Condition{Type: "GatewayRelayReady", Status: metav1.ConditionTrue, Reason: "TokensAvailable", Message: "Gateway relay tokens are configured for discovery-enabled sites"}
	switch {
	case len(unreadable) > 0:
		condition.Status, condition.Reason = metav1.ConditionFalse, "SecretUnreadable"
		condition.Message = "Gateway relay is unavailable; grant read access to Secret(s): " + strings.Join(unreadable, ", ")
	case len(missing) > 0:
		condition.Status, condition.Reason = metav1.ConditionFalse, "SecretMissing"
		condition.Message = "Gateway relay is unavailable; create Secret(s): " + strings.Join(missing, ", ")
	case len(invalid) > 0:
		condition.Status, condition.Reason = metav1.ConditionFalse, "TokenInvalid"
		condition.Message = "Gateway relay is unavailable; Secret token must be base64 for 32 random bytes: " + strings.Join(invalid, ", ")
	}
	return condition, true
}
