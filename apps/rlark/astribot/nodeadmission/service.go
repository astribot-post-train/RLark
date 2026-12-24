// Package nodeadmission gives out the one-time codes that admit machines as nodes, each with the line its machine runs.
// Station API (stationapi) redeems them.
package nodeadmission

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"slices"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/digest"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
)

// Service issues codes for cluster namespaces already resolved by the caller.
type Service struct {
	Client    dynamic.Interface
	Bootstrap Bootstrap
}

// Issue writes the admission of a machine in the cluster's namespace, with marks as its annotations, and makes its code
// and its command.
func (svc Service) Issue(
	ctx context.Context, actor, namespace string, request *IssueRequest, marks map[string]string,
) (Issued, *refuse.Refusal) {
	ttl, err := JoinCodeTTL(request.TTLSeconds)
	if err == nil {
		err = validateIssue(request)
	}
	if err != nil {
		return Issued{}, refuse.Invalid(err.Error())
	}
	join, refused := svc.newJoinCode(ctx)
	if refused != nil {
		return Issued{}, refused
	}
	requested := func(site v1alpha1.SiteNetworkSite) bool { return site.Name == request.Site }
	if request.Site != "" && !slices.ContainsFunc(join.network.Spec.Sites, requested) {
		return Issued{}, refuse.Invalid("the SiteNetwork has no site " + request.Site)
	}
	spec := issuedSpec(request, actor, join.hash, ttl)
	if request.Public {
		join.privateKey = newJoinKey(&spec)
	}
	declared, created, refused := svc.declareAdmission(ctx, metav1.ObjectMeta{
		Namespace: namespace, Name: request.NodeName, Annotations: marks,
	}, spec)
	if refused != nil {
		return Issued{}, refused
	}
	issued, refused := svc.issued(ctx, "issue", declared, join)
	issued.Created = created
	return issued, refused
}

// declareAdmission creates the admission of the node meta names, with its annotations, or replaces what the one it
// has declares.
func (svc Service) declareAdmission(
	ctx context.Context, meta metav1.ObjectMeta, spec v1alpha1.NodeAdmissionSpec,
) (written v1alpha1.NodeAdmission, created bool, refused *refuse.Refusal) {
	admissions := svc.admissions(meta.Namespace)
	admission, err := typedobject.Get[v1alpha1.NodeAdmission](ctx, admissions, meta.Name)
	switch {
	case apierrors.IsNotFound(err):
		written, err = typedobject.Create(ctx, admissions, &v1alpha1.NodeAdmission{
			TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "NodeAdmission"},
			ObjectMeta: meta, Spec: spec,
		})
		return written, true, writeError(ctx, err)
	case err != nil:
		return written, false, writeError(ctx, err)
	case Retiring(&admission):
		return written, false, errRetired
	}
	admission.Spec = spec
	dropJoinMarks(&admission, meta.Annotations)
	written, refused = svc.update(ctx, &admission)
	return written, false, refused
}

func (svc Service) admissions(namespace string) dynamic.ResourceInterface {
	return svc.Client.Resource(stationidentity.NodeAdmissionGVR).Namespace(namespace)
}

func (svc Service) update(ctx context.Context, admission *v1alpha1.NodeAdmission) (v1alpha1.NodeAdmission, *refuse.Refusal) {
	written, err := typedobject.Update(ctx, svc.admissions(admission.Namespace), admission)
	return written, writeError(ctx, err)
}

// issuedSpec is the spec of the admission a request declares, with its new code.
func issuedSpec(request *IssueRequest, actor, codeHash string, ttl time.Duration) v1alpha1.NodeAdmissionSpec {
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
func (svc Service) Reissue(
	ctx context.Context, actor string, admission *v1alpha1.NodeAdmission, ttl time.Duration,
) (Issued, *refuse.Refusal) {
	if Retiring(admission) {
		return Issued{}, errRetired
	}
	join, refused := svc.newJoinCode(ctx)
	if refused != nil {
		return Issued{}, refused
	}
	spec, now := &admission.Spec, metav1.Now()
	spec.PublicKey, spec.RedeemedAt = "", nil
	spec.CodeHash, spec.ExpiresAt, spec.IssuedBy, spec.IssuedAt = join.hash, metav1.NewTime(now.Add(ttl)), actor, &now
	if spec.JoinKey != "" {
		join.privateKey = newJoinKey(spec)
	}
	dropJoinMarks(admission, nil)
	written, refused := svc.update(ctx, admission)
	if refused != nil {
		return Issued{}, refused
	}
	return svc.issued(ctx, "reissue", written, join)
}

// Revoke expires a pending code while leaving a previously redeemed admission intact.
func (svc Service) Revoke(ctx context.Context, actor string, admission *v1alpha1.NodeAdmission) (View, *refuse.Refusal) {
	now := time.Now()
	switch view := ViewOf(admission, now); view.State {
	case StatePending:
	case StateExpired:
		return view, nil
	default:
		return View{}, refuse.Conflict("a machine has redeemed the code; remove the node instead " +
			"(a removal by name also clears a join that never made a node)")
	}
	admission.Spec.ExpiresAt = metav1.NewTime(now)
	written, refused := svc.update(ctx, admission)
	if refused != nil {
		return View{}, refused
	}
	view := ViewOf(&written, now)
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
func (svc Service) newJoinCode(ctx context.Context) (joinCode, *refuse.Refusal) {
	network, err := stationidentity.SiteNetworkOrEmpty(ctx, svc.Client)
	if err != nil {
		return joinCode{}, refuse.Unavailable("SiteNetwork request failed")
	}
	caDigest, err := svc.Bootstrap.Digest(ctx, "/v1/bootstrap/ca")
	if err != nil {
		log.FromContext(ctx).Error(err, "read Station API's bootstrap CA")
		return joinCode{}, refuse.Unavailable("Station API does not serve its bootstrap CA")
	}
	code := strings.ToLower(rand.Text())[:JoinCodeLength]
	return joinCode{
		network: network, caDigest: caDigest, code: code, hash: digest.Hex([]byte(code)),
	}, nil
}

// newJoinKey gives the admission's spec the public key of a public code's tunnel and returns the private one.
func newJoinKey(spec *v1alpha1.NodeAdmissionSpec) string {
	key, _ := ecdh.X25519().GenerateKey(rand.Reader) // crypto/rand does not fail
	spec.JoinKey = base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
	return base64.StdEncoding.EncodeToString(key.Bytes())
}

// CleanupAnnotation binds a retired, unused admission to its SSH join.
const CleanupAnnotation = "station.rlark.io/ssh-admission-cleanup"

// Retiring says the admission is on its way out: no machine may redeem it and no new code is given for it.
func Retiring(admission metav1.Object) bool {
	return admission.GetAnnotations()[CleanupAnnotation] != "" || admission.GetDeletionTimestamp() != nil
}

// joinMarks are the annotations that say how an admission's machine was joined.
var joinMarks = []string{
	SSHLoginAnnotation, SSHHostKeyAnnotation, InstallFailureAnnotation,
	v1alpha1.JoinTokenIssuedAnnotation, v1alpha1.SelfHealedAnnotation, v1alpha1.SSHJoinUIDAnnotation,
}

// dropJoinMarks drops the marks of how the admission's machine was joined (a new code drops them) and sets marks.
func dropJoinMarks(admission *v1alpha1.NodeAdmission, marks map[string]string) {
	for _, key := range joinMarks {
		delete(admission.Annotations, key)
	}
	for key, value := range marks {
		metav1.SetMetaDataAnnotation(&admission.ObjectMeta, key, value)
	}
}

// issued is the one answer that carries the code and its command.
func (svc Service) issued(ctx context.Context, action string, written v1alpha1.NodeAdmission, join joinCode) (Issued, *refuse.Refusal) {
	view := ViewOf(&written, time.Now())
	command, refused := svc.joinCommand(ctx, &written, view, join)
	if refused != nil {
		return Issued{}, refused
	}
	audit := []any{
		"action", action, "actor", view.IssuedBy, "cluster", view.ClusterID, "node", view.NodeName, "expiresAt", view.ExpiresAt,
	}
	if join.privateKey != "" {
		audit = append(audit, "public", true)
	}
	log.FromContext(ctx).WithName("audit").Info("node admission", audit...)
	return Issued{Admission: view, Code: join.code, Command: command}, nil
}

// joinCommand is the line the machine of a written admission runs. One that cannot be made loses the code: a new
// code replaces it.
func (svc Service) joinCommand(
	ctx context.Context, written *v1alpha1.NodeAdmission, view View, join joinCode,
) (string, *refuse.Refusal) {
	if join.privateKey != "" {
		command, err := svc.publicCommand(ctx, written, join)
		if err != nil {
			return "", refuse.Unavailable("the admission is written but its command cannot be made (" + err.Error() + "); give out a new code")
		}
		return command, nil
	}
	command, err := svc.siteCommand(ctx, view, join)
	if err != nil {
		log.FromContext(ctx).Error(err, "make the join command", "cluster", view.ClusterID, "node", view.NodeName)
		return "", refuse.Unavailable("the admission is written but its command cannot be made; give out a new code")
	}
	return command, nil
}
