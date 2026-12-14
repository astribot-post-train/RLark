package stationidentity

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

// AdmissionService issues codes for cluster namespaces already resolved by the caller.
type AdmissionService struct {
	SiteNetwork func(context.Context) (*unstructured.Unstructured, error)
	Admissions  func(string) dynamic.ResourceInterface
	NodeClasses NodeClassReader
	Bootstrap   AdmissionBootstrap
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
	network, caDigest, code, codeHash, refused := svc.newJoinCodeFor(ctx)
	if refused != nil {
		return IssuedAdmission{}, 0, refused
	}
	declared := func(site v1alpha1.SiteNetworkSite) bool { return site.Name == request.Site }
	if request.Site != "" && !slices.ContainsFunc(network.Spec.Sites, declared) {
		return IssuedAdmission{}, 0, refuseAdmission(http.StatusBadRequest, "the SiteNetwork has no site "+request.Site)
	}
	spec := issuedSpec(request, actor, codeHash, ttl)
	join, refused := newJoin(&spec, request.Public)
	if refused != nil {
		return IssuedAdmission{}, 0, refused
	}
	resource := svc.Admissions(namespace)
	existing, err := resource.Get(ctx, request.NodeName, metav1.GetOptions{})
	var written *unstructured.Unstructured
	status := http.StatusOK
	switch {
	case apierrors.IsNotFound(err):
		status = http.StatusCreated
		written, err = resource.Create(ctx, untyped(&v1alpha1.NodeAdmission{
			TypeMeta:   metav1.TypeMeta{APIVersion: v1alpha1.GroupVersion.String(), Kind: "NodeAdmission"},
			ObjectMeta: metav1.ObjectMeta{Name: request.NodeName, Namespace: namespace, Annotations: marks}, Spec: spec,
		}), metav1.CreateOptions{})
	case err == nil:
		if existing.GetAnnotations()[AdmissionCleanupAnnotation] != "" || existing.GetDeletionTimestamp() != nil {
			return IssuedAdmission{}, 0, refuseAdmission(http.StatusConflict, "the admission is being retired")
		}
		admission := typed[v1alpha1.NodeAdmission](existing.Object)
		admission.Spec = spec
		dropJoinMarks(admission, marks)
		written, err = resource.Update(ctx, untyped(admission), metav1.UpdateOptions{})
	}
	if refused := nodeAdmissionWriteError(ctx, err); refused != nil {
		return IssuedAdmission{}, 0, refused
	}
	issued, refused := svc.issuedNodeAdmission(ctx, network, written, code, caDigest, "issue", join)
	return issued, status, refused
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
	if object.GetAnnotations()[AdmissionCleanupAnnotation] != "" || object.GetDeletionTimestamp() != nil {
		return IssuedAdmission{}, refuseAdmission(http.StatusConflict, "the admission is being retired")
	}
	network, caDigest, code, codeHash, refused := svc.newJoinCodeFor(ctx)
	if refused != nil {
		return IssuedAdmission{}, refused
	}
	admission := typed[v1alpha1.NodeAdmission](object.Object)
	spec, now := &admission.Spec, metav1.Now()
	spec.PublicKey, spec.RedeemedAt = "", nil
	spec.CodeHash, spec.ExpiresAt, spec.IssuedBy, spec.IssuedAt = codeHash, metav1.NewTime(now.Add(ttl)), actor, &now
	join, refused := newJoin(spec, spec.JoinKey != "")
	if refused != nil {
		return IssuedAdmission{}, refused
	}
	dropJoinMarks(admission, nil)
	written, err := resource.Update(ctx, untyped(admission), metav1.UpdateOptions{})
	if refused := nodeAdmissionWriteError(ctx, err); refused != nil {
		return IssuedAdmission{}, refused
	}
	return svc.issuedNodeAdmission(ctx, network, written, code, caDigest, "reissue", join)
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

// newJoinCodeFor reads what a machine's command is made of (the SiteNetwork, the digest of Station API's
// bootstrap CA) and makes a code: nothing is admitted unless the command can be made.
func (svc AdmissionService) newJoinCodeFor(ctx context.Context) (network *v1alpha1.SiteNetwork, caDigest, code, codeHash string, refused *AdmissionError) {
	object, err := svc.SiteNetwork(ctx)
	if err != nil {
		return nil, "", "", "", refuseAdmission(http.StatusBadGateway, "SiteNetwork request failed")
	}
	if caDigest, err = svc.Bootstrap.Digest(ctx, "/v1/bootstrap/ca"); err != nil {
		log.FromContext(ctx).Error(err, "read Station API's bootstrap CA")
		return nil, "", "", "", refuseAdmission(http.StatusBadGateway, "Station API does not serve its bootstrap CA")
	}
	code, codeHash = NewJoinCode()
	return typed[v1alpha1.SiteNetwork](object.Object), caDigest, code, codeHash, nil
}

// SSHJoinUIDAnnotation associates the code or removal with an SSH join attempt.
const SSHJoinUIDAnnotation = "station.rlark.io/ssh-join-uid"

// AdmissionCleanupAnnotation binds a retired, unused admission to its SSH join.
const AdmissionCleanupAnnotation = "station.rlark.io/ssh-admission-cleanup"

// dropJoinMarks drops the marks of how the admission's machine was joined (a new code drops them) and sets marks.
func dropJoinMarks(admission metav1.Object, marks map[string]string) {
	annotations := admission.GetAnnotations()
	for _, key := range []string{AdmissionSSHLoginAnnotation, AdmissionSSHHostKeyAnnotation, AdmissionInstallFailureAnnotation, JoinTokenIssuedAnnotation, SelfHealedAnnotation, SSHJoinUIDAnnotation} {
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

// publicJoin is what the command of a public code holds besides the code.
type publicJoin struct {
	privateKey string
}

// newJoin gives the admission's spec the key of a public code's tunnel, whose private half only the answer carries.
func newJoin(spec *v1alpha1.NodeAdmissionSpec, public bool) (*publicJoin, *AdmissionError) {
	if !public {
		return nil, nil
	}
	key, _ := ecdh.X25519().GenerateKey(rand.Reader) // crypto/rand does not fail
	spec.JoinKey = base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
	return &publicJoin{privateKey: base64.StdEncoding.EncodeToString(key.Bytes())}, nil
}

// joinDocument waits for the document station-controller computes of the tunnel of a public code just given out.
func (svc AdmissionService) joinDocument(ctx context.Context, written *unstructured.Unstructured) (string, error) {
	for deadline := time.Now().Add(joinDocumentWait); ; {
		object, err := svc.Admissions(written.GetNamespace()).Get(ctx, written.GetName(), metav1.GetOptions{})
		if err != nil {
			return "", err
		}
		status := typed[v1alpha1.NodeAdmission](object.Object).Status
		if status.ObservedGeneration >= written.GetGeneration() && status.JoinConfig != "" {
			return status.JoinConfig, nil
		}
		if !time.Now().Before(deadline) {
			return "", fmt.Errorf("station-controller has computed no tunnel for it in %s: %s", joinDocumentWait, status.Reason)
		}
		time.Sleep(joinDocumentStep)
	}
}

// How long the Gateway waits for station-controller's answer to a public code, and how often it looks.
var joinDocumentWait, joinDocumentStep = 30 * time.Second, time.Second

// issuedNodeAdmission is the one answer that carries the code and its command.
func (svc AdmissionService) issuedNodeAdmission(ctx context.Context, network *v1alpha1.SiteNetwork, written *unstructured.Unstructured, code, caDigest, action string, join *publicJoin) (IssuedAdmission, *AdmissionError) {
	view := AdmissionView(written, time.Now())
	if join != nil {
		document, err := svc.joinDocument(ctx, written)
		command := ""
		if err == nil {
			command, err = PublicJoinCommand(document, join.privateKey, svc.Bootstrap.TunnelAddress(), code, caDigest)
		}
		if err != nil {
			return IssuedAdmission{}, refuseAdmission(http.StatusBadGateway, "the admission is written but its command cannot be made ("+err.Error()+"); give out a new code")
		}
		log.FromContext(ctx).WithName("audit").Info("node admission", "action", action, "actor", view.IssuedBy,
			"cluster", view.ClusterID, "node", view.NodeName, "expiresAt", view.ExpiresAt, "public", true)
		return IssuedAdmission{Admission: view, Code: code, Command: command}, nil
	}
	command, err := JoinCommand(ctx, network, view.ClusterID, view.NodeName, view.Site, view.NodeClass, code, caDigest, svc.Bootstrap, svc.NodeClasses)
	if err != nil {
		// The admission is written and its code is lost with this answer:
		// a new code replaces it.
		log.FromContext(ctx).Error(err, "make the join command", "cluster", view.ClusterID, "node", view.NodeName)
		return IssuedAdmission{}, refuseAdmission(http.StatusBadGateway, "the admission is written but its command cannot be made; give out a new code")
	}
	log.FromContext(ctx).WithName("audit").Info("node admission", "action", action, "actor", view.IssuedBy,
		"cluster", view.ClusterID, "node", view.NodeName, "expiresAt", view.ExpiresAt)
	return IssuedAdmission{Admission: view, Code: code, Command: command}, nil
}
