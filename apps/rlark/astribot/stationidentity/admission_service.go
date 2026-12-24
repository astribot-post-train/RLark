package stationidentity

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"maps"
	"net/http"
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

// AdmissionError carries the admission status and message for HTTP and internal callers.
type AdmissionError struct {
	Status int
	err    error
}

func (e *AdmissionError) Error() string { return e.err.Error() }

func refuseAdmission(status int, message string) *AdmissionError {
	return &AdmissionError{Status: status, err: errors.New(message)}
}

var errAdmissionRetired = refuseAdmission(http.StatusConflict, "the admission is being retired")

// Issue writes the admission of a machine in the cluster's namespace and
// makes its code and its command: what the code tab and the SSH tab both do,
// and what any part of the Gateway that joins a machine calls.
func (svc AdmissionService) Issue(ctx context.Context, actor, namespace string, request *IssueAdmissionRequest, marks map[string]string) (IssuedAdmission, int, *AdmissionError) {
	ttl, err := JoinCodeTTL(request.TTLSeconds)
	if err == nil {
		err = ValidateIssueAdmission(request)
	}
	if err != nil {
		return IssuedAdmission{}, 0, &AdmissionError{Status: http.StatusBadRequest, err: err}
	}
	join, refused := svc.newJoinCode(ctx)
	if refused != nil {
		return IssuedAdmission{}, 0, refused
	}
	declared := func(site v1alpha1.SiteNetworkSite) bool { return site.Name == request.Site }
	if request.Site != "" && !slices.ContainsFunc(join.network.Spec.Sites, declared) {
		return IssuedAdmission{}, 0, refuseAdmission(http.StatusBadRequest, "the SiteNetwork has no site "+request.Site)
	}
	spec := issuedSpec(request, actor, join.hash, ttl)
	if request.Public {
		join.privateKey = newJoinKey(&spec)
	}
	written, status, refused := svc.declareAdmission(ctx, namespace, request.NodeName, spec, marks)
	if refused != nil {
		return IssuedAdmission{}, 0, refused
	}
	issued, refused := svc.issuedNodeAdmission(ctx, "issue", written, join)
	return issued, status, refused
}

// declareAdmission creates the admission of the node (201), or replaces what the one it has declares (200).
func (svc AdmissionService) declareAdmission(ctx context.Context, namespace, nodeName string, spec v1alpha1.NodeAdmissionSpec, marks map[string]string) (*unstructured.Unstructured, int, *AdmissionError) {
	resource := svc.Client.Resource(NodeAdmissionGVR).Namespace(namespace)
	existing, err := resource.Get(ctx, nodeName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		created, err := resource.Create(ctx, untyped(&v1alpha1.NodeAdmission{
			TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "NodeAdmission"},
			ObjectMeta: metav1.ObjectMeta{Name: nodeName, Namespace: namespace, Annotations: marks}, Spec: spec,
		}), metav1.CreateOptions{})
		return created, http.StatusCreated, nodeAdmissionWriteError(ctx, err)
	}
	if err != nil {
		return nil, 0, nodeAdmissionWriteError(ctx, err)
	}
	if retiring(existing) {
		return nil, 0, errAdmissionRetired
	}
	admission := typed[v1alpha1.NodeAdmission](existing.Object)
	admission.Spec = spec
	dropJoinMarks(admission, marks)
	updated, err := resource.Update(ctx, untyped(admission), metav1.UpdateOptions{})
	return updated, http.StatusOK, nodeAdmissionWriteError(ctx, err)
}

// issuedSpec is the spec of the admission a request declares, with its new code.
func issuedSpec(request *IssueAdmissionRequest, actor, codeHash string, ttl time.Duration) v1alpha1.NodeAdmissionSpec {
	now := time.Now()
	issuedAt := metav1.NewTime(now)
	spec := v1alpha1.NodeAdmissionSpec{
		ClusterID: request.ClusterID, Site: request.Site, Address: request.Address, NodeClass: request.NodeClass,
		Labels: request.Labels, Taints: request.Taints, CodeHash: codeHash, ExpiresAt: metav1.NewTime(now.Add(ttl)),
		IssuedBy: actor, IssuedAt: &issuedAt,
	}
	if request.Uplink != "" {
		spec.Uplink = &v1alpha1.SiteNetworkUplink{Gateway: request.Uplink}
	}
	if len(request.Machine) > 0 {
		spec.Machine = typed[v1alpha1.NodeMachine](request.Machine)
	}
	if c := request.ControlPlane; c != nil {
		spec.ControlPlane = &v1alpha1.NodeAdmissionControlPlane{Name: c.Name, PodSubnet: c.PodSubnet, ServiceSubnet: c.ServiceSubnet}
	}
	return spec
}

// Reissue replaces the code on a fetched admission, preserving its declared machine.
func (svc AdmissionService) Reissue(ctx context.Context, actor string, object *unstructured.Unstructured, resource dynamic.ResourceInterface, ttl time.Duration) (IssuedAdmission, *AdmissionError) {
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
	written, err := resource.Update(ctx, untyped(admission), metav1.UpdateOptions{})
	if refused := nodeAdmissionWriteError(ctx, err); refused != nil {
		return IssuedAdmission{}, refused
	}
	return svc.issuedNodeAdmission(ctx, "reissue", written, join)
}

// Revoke expires a pending code while leaving a previously redeemed admission intact.
func (svc AdmissionService) Revoke(ctx context.Context, actor string, object *unstructured.Unstructured, resource dynamic.ResourceInterface) (Admission, *AdmissionError) {
	now := time.Now()
	switch view := AdmissionView(object, now); view.State {
	case "Pending":
	case "Expired":
		return view, nil
	default:
		return Admission{}, refuseAdmission(http.StatusConflict, "a machine has redeemed the code; remove the node instead (a removal by name also clears a join that never made a node)")
	}
	admission := typed[v1alpha1.NodeAdmission](object.Object)
	admission.Spec.ExpiresAt = metav1.NewTime(now)
	written, err := resource.Update(ctx, untyped(admission), metav1.UpdateOptions{})
	if refused := nodeAdmissionWriteError(ctx, err); refused != nil {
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
		return joinCode{}, refuseAdmission(http.StatusBadGateway, "SiteNetwork request failed")
	}
	caDigest, err := svc.Bootstrap.Digest(ctx, "/v1/bootstrap/ca")
	if err != nil {
		log.FromContext(ctx).Error(err, "read Station API's bootstrap CA")
		return joinCode{}, refuseAdmission(http.StatusBadGateway, "Station API does not serve its bootstrap CA")
	}
	code, hash := NewJoinCode()
	return joinCode{network: typed[v1alpha1.SiteNetwork](object.Object), caDigest: caDigest, code: code, hash: hash}, nil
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

// dropJoinMarks drops the marks of how the admission's machine was joined (a new code drops them) and sets marks.
func dropJoinMarks(admission metav1.Object, marks map[string]string) {
	annotations := admission.GetAnnotations()
	for _, key := range []string{AdmissionSSHLoginAnnotation, AdmissionSSHHostKeyAnnotation, AdmissionInstallFailureAnnotation, v1alpha1.JoinTokenIssuedAnnotation, v1alpha1.SelfHealedAnnotation, v1alpha1.SSHJoinUIDAnnotation} {
		delete(annotations, key)
	}
	if len(marks) > 0 && annotations == nil {
		annotations = map[string]string{}
	}
	maps.Copy(annotations, marks)
	admission.SetAnnotations(annotations)
}

func nodeAdmissionWriteError(ctx context.Context, err error) *AdmissionError {
	switch {
	case err == nil:
		return nil
	case apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err):
		return refuseAdmission(http.StatusConflict, "the admission changed meanwhile; try again")
	case apierrors.IsInvalid(err):
		return refuseAdmission(http.StatusBadRequest, "the management plane rejected the admission")
	default:
		log.FromContext(ctx).Error(err, "write NodeAdmission")
		return refuseAdmission(http.StatusBadGateway, "NodeAdmission request failed")
	}
}

// issuedNodeAdmission is the one answer that carries the code and its command.
func (svc AdmissionService) issuedNodeAdmission(ctx context.Context, action string, written *unstructured.Unstructured, join joinCode) (IssuedAdmission, *AdmissionError) {
	view := AdmissionView(written, time.Now())
	audit := []any{"action", action, "actor", view.IssuedBy, "cluster", view.ClusterID, "node", view.NodeName, "expiresAt", view.ExpiresAt}
	var command string
	var err error
	// The admission is written: a command that cannot be made loses its code, and a new code replaces it.
	if join.privateKey != "" {
		if command, err = svc.publicCommand(ctx, written, join); err != nil {
			return IssuedAdmission{}, refuseAdmission(http.StatusBadGateway, "the admission is written but its command cannot be made ("+err.Error()+"); give out a new code")
		}
		audit = append(audit, "public", true)
	} else if command, err = svc.siteCommand(ctx, view, join); err != nil {
		log.FromContext(ctx).Error(err, "make the join command", "cluster", view.ClusterID, "node", view.NodeName)
		return IssuedAdmission{}, refuseAdmission(http.StatusBadGateway, "the admission is written but its command cannot be made; give out a new code")
	}
	log.FromContext(ctx).WithName("audit").Info("node admission", audit...)
	return IssuedAdmission{Admission: view, Code: join.code, Command: command}, nil
}
