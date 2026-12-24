package stationidentity

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"slices"
	"time"

	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
)

// AdmissionService issues codes for cluster namespaces already resolved by the caller.
type AdmissionService struct {
	Client    dynamic.Interface
	Bootstrap AdmissionBootstrap
}

// Issue writes the admission of a machine in the cluster's namespace and
// makes its code and its command: what the code tab and the SSH tab both do,
// and what any part of the Gateway that joins a machine calls.
func (svc AdmissionService) Issue(
	ctx context.Context, actor, namespace string, request *IssueAdmissionRequest, marks map[string]string,
) (IssuedAdmission, *AdmissionError) {
	ttl, err := JoinCodeTTL(request.TTLSeconds)
	if err == nil {
		err = ValidateIssueAdmission(request)
	}
	if err != nil {
		return IssuedAdmission{}, &AdmissionError{Refusal: AdmissionInvalid, err: err}
	}
	join, refused := svc.newJoinCode(ctx)
	if refused != nil {
		return IssuedAdmission{}, refused
	}
	requested := func(site v1alpha1.SiteNetworkSite) bool { return site.Name == request.Site }
	if request.Site != "" && !slices.ContainsFunc(join.network.Spec.Sites, requested) {
		return IssuedAdmission{}, refuseAdmission(AdmissionInvalid, "the SiteNetwork has no site "+request.Site)
	}
	spec := issuedSpec(request, actor, join.hash, ttl)
	if request.Public {
		join.privateKey = newJoinKey(&spec)
	}
	declared, created, refused := svc.declareAdmission(ctx, metav1.ObjectMeta{
		Namespace: namespace, Name: request.NodeName, Annotations: marks,
	}, spec)
	if refused != nil {
		return IssuedAdmission{}, refused
	}
	issued, refused := svc.issuedNodeAdmission(ctx, "issue", declared, join)
	issued.Created = created
	return issued, refused
}

// declareAdmission creates the admission of the node meta names, with its annotations, or replaces what the one it
// has declares.
func (svc AdmissionService) declareAdmission(
	ctx context.Context, meta metav1.ObjectMeta, spec v1alpha1.NodeAdmissionSpec,
) (written *unstructured.Unstructured, created bool, refused *AdmissionError) {
	resource := svc.Client.Resource(NodeAdmissionGVR).Namespace(meta.Namespace)
	existing, err := resource.Get(ctx, meta.Name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		written, err := resource.Create(ctx, untyped(&v1alpha1.NodeAdmission{
			TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "NodeAdmission"},
			ObjectMeta: meta, Spec: spec,
		}), metav1.CreateOptions{})
		return written, true, nodeAdmissionWriteError(ctx, err)
	}
	if err != nil {
		return nil, false, nodeAdmissionWriteError(ctx, err)
	}
	if retiring(existing) {
		return nil, false, errAdmissionRetired
	}
	admission := typed[v1alpha1.NodeAdmission](existing.Object)
	admission.Spec = spec
	dropJoinMarks(admission, meta.Annotations)
	written, refused = svc.update(ctx, admission)
	return written, false, refused
}

func (svc AdmissionService) update(
	ctx context.Context, admission *v1alpha1.NodeAdmission,
) (*unstructured.Unstructured, *AdmissionError) {
	admissions := svc.Client.Resource(NodeAdmissionGVR).Namespace(admission.Namespace)
	written, err := admissions.Update(ctx, untyped(admission), metav1.UpdateOptions{})
	return written, nodeAdmissionWriteError(ctx, err)
}

// issuedSpec is the spec of the admission a request declares, with its new code.
func issuedSpec(request *IssueAdmissionRequest, actor, codeHash string, ttl time.Duration) v1alpha1.NodeAdmissionSpec {
	now := time.Now()
	issuedAt := metav1.NewTime(now)
	spec := v1alpha1.NodeAdmissionSpec{
		ClusterID: request.ClusterID, Site: request.Site, Address: request.Address, NodeClass: request.NodeClass,
		Labels: request.Labels, Taints: request.Taints, Machine: request.Machine, ControlPlane: request.ControlPlane,
		CodeHash: codeHash, ExpiresAt: metav1.NewTime(now.Add(ttl)), IssuedBy: actor, IssuedAt: &issuedAt,
	}
	if request.Uplink != "" {
		spec.Uplink = &v1alpha1.SiteNetworkUplink{Gateway: request.Uplink}
	}
	return spec
}

// Reissue replaces the code on a fetched admission, preserving its declared machine.
func (svc AdmissionService) Reissue(
	ctx context.Context, actor string, object *unstructured.Unstructured, ttl time.Duration,
) (IssuedAdmission, *AdmissionError) {
	if retiring(object) {
		return IssuedAdmission{}, errAdmissionRetired
	}
	join, refused := svc.newJoinCode(ctx)
	if refused != nil {
		return IssuedAdmission{}, refused
	}
	admission := typed[v1alpha1.NodeAdmission](object.Object)
	spec, now := &admission.Spec, metav1.Now()
	spec.PublicKey, spec.RedeemedAt = "", nil
	spec.CodeHash, spec.ExpiresAt, spec.IssuedBy, spec.IssuedAt = join.hash, metav1.NewTime(now.Add(ttl)), actor, &now
	if spec.JoinKey != "" {
		join.privateKey = newJoinKey(spec)
	}
	dropJoinMarks(admission, nil)
	written, refused := svc.update(ctx, admission)
	if refused != nil {
		return IssuedAdmission{}, refused
	}
	return svc.issuedNodeAdmission(ctx, "reissue", written, join)
}

// Revoke expires a pending code while leaving a previously redeemed admission intact.
func (svc AdmissionService) Revoke(
	ctx context.Context, actor string, object *unstructured.Unstructured,
) (Admission, *AdmissionError) {
	now := time.Now()
	switch view := AdmissionView(object, now); view.State {
	case "Pending":
	case "Expired":
		return view, nil
	default:
		return Admission{}, refuseAdmission(AdmissionConflict,
			"a machine has redeemed the code; remove the node instead (a removal by name also clears a join that never made a node)")
	}
	admission := typed[v1alpha1.NodeAdmission](object.Object)
	admission.Spec.ExpiresAt = metav1.NewTime(now)
	written, refused := svc.update(ctx, admission)
	if refused != nil {
		return Admission{}, refused
	}
	view := AdmissionView(written, now)
	log.FromContext(ctx).WithName("audit").Info("node admission", "action", "revoke", "actor", actor,
		"cluster", view.ClusterID, "node", view.NodeName)
	return view, nil
}

// joinCode is a new code and what its command is made of besides the admission.
type joinCode struct {
	network    *v1alpha1.SiteNetwork
	caDigest   string
	code, hash string
	// privateKey is the key of a public code's tunnel, which only the answer carries; "" for any other code.
	privateKey string
}

// newJoinCode reads what a machine's command is made of (the SiteNetwork, the digest of Station API's
// bootstrap CA) and makes a code: nothing is admitted unless the command can be made.
func (svc AdmissionService) newJoinCode(ctx context.Context) (joinCode, *AdmissionError) {
	object, err := ReadSiteNetwork(ctx, svc.Client)
	if err != nil {
		return joinCode{}, refuseAdmission(AdmissionUnavailable, "SiteNetwork request failed")
	}
	caDigest, err := svc.Bootstrap.Digest(ctx, "/v1/bootstrap/ca")
	if err != nil {
		log.FromContext(ctx).Error(err, "read Station API's bootstrap CA")
		return joinCode{}, refuseAdmission(AdmissionUnavailable, "Station API does not serve its bootstrap CA")
	}
	code := randomText(JoinCodeLength)
	return joinCode{
		network: typed[v1alpha1.SiteNetwork](object.Object), caDigest: caDigest, code: code, hash: hexDigest([]byte(code)),
	}, nil
}

// newJoinKey gives the admission's spec the public key of a public code's tunnel and returns the private one.
func newJoinKey(spec *v1alpha1.NodeAdmissionSpec) string {
	key, _ := ecdh.X25519().GenerateKey(rand.Reader) // crypto/rand does not fail
	spec.JoinKey = base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
	return base64.StdEncoding.EncodeToString(key.Bytes())
}

// AdmissionCleanupAnnotation binds a retired, unused admission to its SSH join.
const AdmissionCleanupAnnotation = "station.rlark.io/ssh-admission-cleanup"

// retiring says the admission is on its way out: no machine may redeem it and no new code is given for it.
func retiring(admission metav1.Object) bool {
	return admission.GetAnnotations()[AdmissionCleanupAnnotation] != "" || admission.GetDeletionTimestamp() != nil
}

// joinMarks are the annotations that say how an admission's machine was joined.
var joinMarks = []string{
	AdmissionSSHLoginAnnotation, AdmissionSSHHostKeyAnnotation, AdmissionInstallFailureAnnotation,
	v1alpha1.JoinTokenIssuedAnnotation, v1alpha1.SelfHealedAnnotation, v1alpha1.SSHJoinUIDAnnotation,
}

// dropJoinMarks drops the marks of how the admission's machine was joined (a new code drops them) and sets marks.
func dropJoinMarks(admission *v1alpha1.NodeAdmission, marks map[string]string) {
	for _, key := range joinMarks {
		delete(admission.Annotations, key)
	}
	for key, value := range marks {
		setAnnotation(admission, key, value)
	}
}

// issuedNodeAdmission is the one answer that carries the code and its command.
func (svc AdmissionService) issuedNodeAdmission(
	ctx context.Context, action string, written *unstructured.Unstructured, join joinCode,
) (IssuedAdmission, *AdmissionError) {
	view := AdmissionView(written, time.Now())
	command, refused := svc.joinCommand(ctx, written, view, join)
	if refused != nil {
		return IssuedAdmission{}, refused
	}
	audit := []any{"action", action, "actor", view.IssuedBy, "cluster", view.ClusterID, "node", view.NodeName, "expiresAt", view.ExpiresAt}
	if join.privateKey != "" {
		audit = append(audit, "public", true)
	}
	log.FromContext(ctx).WithName("audit").Info("node admission", audit...)
	return IssuedAdmission{Admission: view, Code: join.code, Command: command}, nil
}

// joinCommand is the line the machine of a written admission runs. One that cannot be made loses the code: a new
// code replaces it.
func (svc AdmissionService) joinCommand(
	ctx context.Context, written *unstructured.Unstructured, view Admission, join joinCode,
) (string, *AdmissionError) {
	if join.privateKey != "" {
		command, err := svc.publicCommand(ctx, written, join)
		if err != nil {
			return "", refuseAdmission(AdmissionUnavailable,
				"the admission is written but its command cannot be made ("+err.Error()+"); give out a new code")
		}
		return command, nil
	}
	command, err := svc.siteCommand(ctx, view, join)
	if err != nil {
		log.FromContext(ctx).Error(err, "make the join command", "cluster", view.ClusterID, "node", view.NodeName)
		return "", refuseAdmission(AdmissionUnavailable, "the admission is written but its command cannot be made; give out a new code")
	}
	return command, nil
}
