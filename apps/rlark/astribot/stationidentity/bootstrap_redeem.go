package stationidentity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	stationadmission "github.com/rlinf/rlark/astribot/station/admission"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

// SelfHealedAnnotation is, on a NodeAdmission, what RLark found of an earlier
// attempt of the machine and cleared away by itself, said as the console
// shows it. station-controller writes it too.
const SelfHealedAnnotation = "station.rlark.io/self-healed"

// JoinTokenIssuedAnnotation is, on a NodeAdmission, when Station API last gave
// the machine that redeemed it a token to join its cluster with.
const JoinTokenIssuedAnnotation = "station.rlark.io/join-token-issued-at"

// Redeem binds the code to the machine's key, and once station-controller has
// computed the machine's tunnel returns it with a fresh join token.
func (b *Bootstrap) Redeem(ctx context.Context, code, publicKey string) (stationadmission.Answer, int, error) {
	admission, all, err := b.admission(ctx, code)
	if err != nil {
		return stationadmission.Answer{}, 0, err
	}
	if admission == nil {
		return stationadmission.Answer{State: "rejected", Reason: "unknown code"}, http.StatusNotFound, nil
	}
	if admission.Annotations[AdmissionCleanupAnnotation] != "" || admission.DeletionTimestamp != nil {
		return stationadmission.Answer{State: "rejected", Reason: "the code is being retired"}, http.StatusGone, nil
	}
	spec, status := admission.Spec, admission.Status
	switch {
	case spec.PublicKey == "":
		return b.bind(ctx, admission, all, publicKey)
	case spec.PublicKey != publicKey:
		return stationadmission.Answer{State: "rejected", Reason: "the code was redeemed by another machine"}, http.StatusConflict, nil
	}
	// A status that has not seen this redemption yet is not an answer to it:
	// a code given to a node for joining again leaves the old "Joined" there
	// until station-controller has answered.
	pending := stationadmission.Answer{State: "pending", Reason: "waiting for station-controller"}
	if status.ObservedGeneration != admission.Generation {
		return pending, http.StatusAccepted, nil
	}
	if status.Phase == v1alpha1.NodeAdmissionJoined {
		return stationadmission.Answer{State: "rejected", Reason: "the node has already joined"}, http.StatusGone, nil
	}
	if status.Config == "" || status.PublicKey != publicKey {
		if status.Reason != "" {
			pending.Reason = status.Reason
		}
		return pending, http.StatusAccepted, nil
	}
	ready := stationadmission.Answer{State: "ready", ClusterID: spec.ClusterID, NodeName: admission.Name,
		TunnelAddress: status.Address, Config: json.RawMessage(status.Config)}
	if c := spec.ControlPlane; c != nil {
		ready.ControlPlane = &stationadmission.ControlPlane{Name: c.Name, PodSubnet: c.PodSubnet, ServiceSubnet: c.ServiceSubnet}
		return ready, http.StatusOK, nil
	}
	return b.withJoinToken(ctx, admission, ready)
}

// withJoinToken completes the answer of a node that joins a cluster already there, once its site's registry cache
// is ready: a fresh join token, and the labels it declares.
func (b *Bootstrap) withJoinToken(ctx context.Context, admission *v1alpha1.NodeAdmission, ready stationadmission.Answer) (stationadmission.Answer, int, error) {
	clusterID := ready.ClusterID
	message, err := b.registryCachePending(ctx, clusterID)
	if err != nil {
		return stationadmission.Answer{}, 0, err
	}
	if message != "" {
		return stationadmission.Answer{State: "pending", Reason: message}, http.StatusAccepted, nil
	}
	member, server, caHash, err := b.joinable(ctx, clusterID)
	if err != nil {
		return stationadmission.Answer{}, 0, err
	}
	join, err := newJoinToken(ctx, member, clusterID, admission.Name, caHash, clock(b.Now))
	if err != nil {
		return stationadmission.Answer{}, 0, err
	}
	// The machine joins where every node of the cluster reaches its API: what
	// cluster-info says, which kubeadm join goes on with after its discovery anyway.
	join.APIServer = server
	if ready.Labels, err = b.declareLabels(ctx, admission, clusterID); err != nil {
		return stationadmission.Answer{}, 0, err
	}
	if err := b.markJoinTokenIssued(ctx, admission); err != nil {
		return stationadmission.Answer{}, 0, err
	}
	ready.Join, ready.Taints = &join, strings.Join(admission.Spec.Taints, ",")
	return ready, http.StatusOK, nil
}

// markJoinTokenIssued records where the join stands, for the admission to say where it stopped: the machine has
// what it joins its cluster with from now on.
func (b *Bootstrap) markJoinTokenIssued(ctx context.Context, admission *v1alpha1.NodeAdmission) error {
	if admission.Annotations[JoinTokenIssuedAnnotation] >= timestamp(admission.Spec.RedeemedAt) {
		return nil
	}
	setAnnotation(admission, JoinTokenIssuedAnnotation, clock(b.Now).UTC().Format(time.RFC3339))
	admissions := b.Management.Resource(NodeAdmissionGVR).Namespace(admission.Namespace)
	if _, err := admissions.Update(ctx, untyped(admission), metav1.UpdateOptions{}); err != nil && !apierrors.IsConflict(err) {
		return fmt.Errorf("record that the machine has its join token: %w", err)
	}
	return nil
}

// bind binds an unredeemed code to the machine's key. The code is bound only
// once its cluster can give the machine what it joins with: a refusal leaves
// the code as it was. (A control plane's cluster is there only once the machine is.)
func (b *Bootstrap) bind(ctx context.Context, admission *v1alpha1.NodeAdmission, all []v1alpha1.NodeAdmission, publicKey string) (stationadmission.Answer, int, error) {
	now := metav1.NewTime(clock(b.Now))
	if !now.Before(&admission.Spec.ExpiresAt) {
		return stationadmission.Answer{State: "rejected", Reason: "the code has expired"}, http.StatusGone, nil
	}
	if admission.Spec.ControlPlane == nil {
		if _, _, _, err := b.joinable(ctx, admission.Spec.ClusterID); err != nil {
			return stationadmission.Answer{}, 0, err
		}
	}
	cleared, err := b.reclaim(ctx, admission, all, publicKey)
	if err != nil {
		return stationadmission.Answer{}, 0, err
	}
	if len(cleared) > 0 {
		setAnnotation(admission, SelfHealedAnnotation, fmt.Sprintf(msgSelfHealed, strings.Join(cleared, "、")))
	}
	admission.Spec.PublicKey, admission.Spec.RedeemedAt = publicKey, &now
	admissions := b.Management.Resource(NodeAdmissionGVR).Namespace(admission.Namespace)
	if _, err := admissions.Update(ctx, untyped(admission), metav1.UpdateOptions{}); err != nil && !apierrors.IsConflict(err) {
		return stationadmission.Answer{}, 0, fmt.Errorf("record the redeemed code: %w", err)
	}
	return stationadmission.Answer{State: "pending", Reason: "waiting for station-controller"}, http.StatusAccepted, nil
}

// reclaim deletes what a machine left of the joins it began with this key and
// never finished: the admissions it redeemed under other names that never led
// to a node. A machine keeps its key across attempts, so another code it
// redeems is the same machine starting over; until those go, the SiteNetwork
// has two members with one key and configures neither. An admission a node
// joined with, one of a node joining again, or one of a discovered machine
// (Serial, the Machine's own) is not an attempt left behind. It answers the
// names it cleared.
func (b *Bootstrap) reclaim(ctx context.Context, redeeming *v1alpha1.NodeAdmission, all []v1alpha1.NodeAdmission, publicKey string) ([]string, error) {
	var cleared []string
	for _, other := range all {
		if other.Namespace == redeeming.Namespace && other.Name == redeeming.Name || other.Spec.PublicKey != publicKey || other.Spec.Serial != "" ||
			other.Status.Phase == v1alpha1.NodeAdmissionJoined || other.Status.RejoinsNodeUID != "" {
			continue
		}
		options := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &other.UID}}
		err := b.Management.Resource(NodeAdmissionGVR).Namespace(other.Namespace).Delete(ctx, other.Name, options)
		if err != nil && !apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("clear the unfinished admission %s/%s of this machine: %w", other.Namespace, other.Name, err)
		}
		cleared = append(cleared, other.Spec.ClusterID+"/"+other.Name)
	}
	return cleared, nil
}

// registryCachePending says why a node of a site whose registry cache is still
// being filled waits: it would pull through the uplink what the cache is there
// to spare it. A cluster with no cache waits for none.
func (b *Bootstrap) registryCachePending(ctx context.Context, clusterID string) (string, error) {
	list, err := b.Management.Resource(addonGVR).Namespace(clusterID).List(ctx, metav1.ListOptions{})
	if err != nil {
		return "", fmt.Errorf("list the Addons of %s: %w", clusterID, err)
	}
	for i := range list.Items {
		addon := &list.Items[i]
		phase := nestedString(addon, "status", "phase")
		seen, _, _ := unstructured.NestedInt64(addon.Object, "status", "observedGeneration")
		cache := nestedString(addon, "spec", "addonName") == "site-registry" && nestedString(addon, "spec", "values", "role") == "cache"
		if !cache || phase == "Ready" && seen == addon.GetGeneration() {
			continue
		}
		if message := nestedString(addon, "status", "message"); message != "" && phase != "Ready" {
			return message, nil
		}
		return "the site's registry cache " + addon.GetName() + " has not reported on its last change yet", nil
	}
	return "", nil
}

// declareLabels writes the node's labels on its management Node and answers
// them as the installer takes them. A machine that joins by a code is one RLark
// manages, like a machine joined by a node operation: the cluster's agents
// report only such nodes. A machine installed anew under a name the management
// plane knows has a management Node already, whose agent would put the labels
// declared before back over what this admission declares.
func (b *Bootstrap) declareLabels(ctx context.Context, admission *v1alpha1.NodeAdmission, clusterID string) (string, error) {
	labels := map[string]string{}
	maps.Copy(labels, admission.Spec.Labels)
	labels["rlark.io/enabled"], labels["rlark.io/cluster-id"] = "true", clusterID
	if admission.Spec.Machine != nil && admission.Spec.Machine.Category == v1alpha1.MachineCategoryServer {
		labels["station.rlark.io/machine-type"] = "server"
	}
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{"labels": labels}})
	// The admission stands in the cluster's agent namespace, where its management Nodes are.
	nodes := b.Management.Resource(rlarkNodeGVR).Namespace(admission.Namespace)
	if _, err := nodes.Patch(ctx, admission.Name, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil && !apierrors.IsNotFound(err) {
		return "", fmt.Errorf("declare the labels on management Node %s/%s: %w", admission.Namespace, admission.Name, err)
	}
	pairs := make([]string, 0, len(labels))
	for key, value := range labels {
		pairs = append(pairs, key+"="+value)
	}
	sort.Strings(pairs)
	return strings.Join(pairs, ","), nil
}

// RedeemRefusal is a redemption the machine's cluster refuses, said as an
// administrator acts on it. One before the code is bound to the machine
// leaves the code as it was; one after it, the same machine (the same key)
// redeems again once it is fixed.
type RedeemRefusal struct{ Reason string }

func (r *RedeemRefusal) Error() string { return r.Reason }

// memberRefusal says what the cluster refused Station API, and which part of
// astribot/station/deploy/member-rbac.yaml lets it when it is permission.
func memberRefusal(clusterID, what, role string, err error) *RedeemRefusal {
	if apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) {
		return &RedeemRefusal{fmt.Sprintf(msgMemberForbidden, what, clusterID, role)}
	}
	return &RedeemRefusal{fmt.Sprintf(msgMemberFailed, what, clusterID, err)}
}

// joinable says whether the machine's cluster can give it what it joins
// with: where its API is and the CA it pins (kube-public/cluster-info, host:port
// of its server), and a join token.
func (b *Bootstrap) joinable(ctx context.Context, clusterID string) (member kubernetes.Interface, server, caHash string, err error) {
	member, err = b.Member(ctx, clusterID)
	if err != nil {
		return nil, "", "", &RedeemRefusal{fmt.Sprintf(msgMemberUnreached, clusterID, err)}
	}
	info, err := member.CoreV1().ConfigMaps("kube-public").Get(ctx, "cluster-info", metav1.GetOptions{})
	if err != nil {
		return nil, "", "", memberRefusal(clusterID, msgReadClusterInfo, "station-api-cluster-info", err)
	}
	kubeconfig, err := clientcmd.Load([]byte(info.Data["kubeconfig"]))
	if err != nil || len(kubeconfig.Clusters) != 1 {
		return nil, "", "", &RedeemRefusal{fmt.Sprintf(msgNoSingleCluster, clusterID)}
	}
	for _, cluster := range kubeconfig.Clusters {
		endpoint, err := url.Parse(cluster.Server)
		if err != nil || endpoint.Host == "" {
			return nil, "", "", &RedeemRefusal{fmt.Sprintf(msgNoAPIAddress, clusterID)}
		}
		server = endpoint.Host
		block, _ := pem.Decode(cluster.CertificateAuthorityData)
		if block == nil {
			return nil, "", "", &RedeemRefusal{fmt.Sprintf(msgNoCACertificate, clusterID)}
		}
		certificate, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, "", "", &RedeemRefusal{fmt.Sprintf(msgBadCACertificate, clusterID, err)}
		}
		sum := sha256.Sum256(certificate.RawSubjectPublicKeyInfo)
		caHash = "sha256:" + hex.EncodeToString(sum[:])
	}
	review, err := member.AuthorizationV1().SelfSubjectAccessReviews().Create(ctx, &authorizationv1.SelfSubjectAccessReview{
		Spec: authorizationv1.SelfSubjectAccessReviewSpec{ResourceAttributes: &authorizationv1.ResourceAttributes{Namespace: "kube-system", Verb: "create", Resource: "secrets"}},
	}, metav1.CreateOptions{})
	if err != nil {
		return nil, "", "", memberRefusal(clusterID, msgCheckJoinToken, "station-api-join-token", err)
	}
	if !review.Status.Allowed {
		return nil, "", "", &RedeemRefusal{fmt.Sprintf(msgMemberForbidden, msgCreateJoinToken, clusterID, "station-api-join-token")}
	}
	return member, server, caHash, nil
}

// newJoinToken creates a kubeadm bootstrap token that lives half an hour,
// with the hash of the cluster's CA kubeadm join pins.
func newJoinToken(ctx context.Context, member kubernetes.Interface, clusterID, nodeName, caHash string, now time.Time) (stationadmission.Join, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	random := make([]byte, 22)
	_, _ = rand.Read(random) // crypto/rand does not fail
	for i := range random {
		random[i] = alphabet[int(random[i])%len(alphabet)]
	}
	id, secret := string(random[:6]), string(random[6:])
	_, err := member.CoreV1().Secrets("kube-system").Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "bootstrap-token-" + id, Namespace: "kube-system"},
		Type:       corev1.SecretTypeBootstrapToken,
		StringData: map[string]string{
			"token-id": id, "token-secret": secret, "expiration": now.Add(30 * time.Minute).UTC().Format(time.RFC3339),
			"usage-bootstrap-authentication": "true", "usage-bootstrap-signing": "true",
			"auth-extra-groups": "system:bootstrappers:kubeadm:default-node-token",
			"description":       "RLark node admission of " + nodeName,
		},
	}, metav1.CreateOptions{})
	if err != nil {
		return stationadmission.Join{}, memberRefusal(clusterID, msgCreateJoinToken, "station-api-join-token", err)
	}
	return stationadmission.Join{Token: id + "." + secret, CACertHash: caHash}, nil
}
