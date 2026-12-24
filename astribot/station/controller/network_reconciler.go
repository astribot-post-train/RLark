package controller

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"github.com/rlinf/rlark/astribot/station/network"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

// NetworkReconciler answers every NetworkEnrollment from the one SiteNetwork:
// it allocates addresses, computes each node's peers and routes, and writes
// the result to the enrollment's status, where station-api serves it.
// The whole network is one reconcile key, so answers never race.
//
// It also says what the Hubs see of every Leaf (status.links). Hubs report
// every 30 s; rather than compute the network on each report, the reconcile
// repeats every linkInterval and reads the reports the enrollments hold
// (status.observation). A Leaf's status is written when a link changes state
// and, while a link is Unanswered, once per Hub report to keep the counter
// the next report is compared with; a Connected or Silent link writes nothing.
type NetworkReconciler struct {
	client  client.Client
	reader  client.Reader
	network types.NamespacedName
	now     func() time.Time
	// MemberCredentialNamespaces hold the Secrets the management plane
	// reaches the member clusters' APIs with.
	MemberCredentialNamespaces []string
}

const (
	linkInterval = 30 * time.Second
	// A session that is alive has a handshake at most two minutes old; a
	// Leaf whose handshakes fail gives up the old session after three.
	linkHandshakeAge = 3 * time.Minute
	// A Hub that has not reported for this long says nothing about its Leaves.
	linkReportAge = 2 * time.Minute
)

func NewNetworkReconciler(
	writer client.Client, reader client.Reader, siteNetwork types.NamespacedName, now func() time.Time,
) *NetworkReconciler {
	return &NetworkReconciler{client: writer, reader: reader, network: siteNetwork, now: now}
}

func (r *NetworkReconciler) SetupWithManager(mgr manager.Manager) error {
	whole := handler.EnqueueRequestsFromMapFunc(func(context.Context, client.Object) []reconcile.Request {
		return []reconcile.Request{{NamespacedName: r.network}}
	})
	return ctrl.NewControllerManagedBy(mgr).Named("site-network").
		For(&stationv1alpha1.SiteNetwork{}).
		Watches(&stationv1alpha1.NetworkEnrollment{}, whole, builder.WithPredicates(predicate.Funcs{
			// Heartbeats touch every enrollment's status; only its spec, or
			// its node going into or out of Conflict, alters the network.
			UpdateFunc: func(e event.UpdateEvent) bool {
				before, after := e.ObjectOld.(*stationv1alpha1.NetworkEnrollment), e.ObjectNew.(*stationv1alpha1.NetworkEnrollment)
				conflicted := nodeState(before) == stationv1alpha1.NodeStateConflict
				conflicts := nodeState(after) == stationv1alpha1.NodeStateConflict
				return before.Generation != after.Generation || conflicted != conflicts
			},
		})).
		Watches(&stationv1alpha1.NodeAdmission{}, whole).
		Watches(&stationv1alpha1.NodeClass{}, whole).
		Watches(&stationv1alpha1.Machine{}, whole, builder.WithPredicates(predicate.Funcs{
			// Every sighting touches a Machine's status; only the key its
			// entry device shows alters what the hubs look for.
			UpdateFunc: func(e event.UpdateEvent) bool {
				before, after := e.ObjectOld.(*stationv1alpha1.Machine), e.ObjectNew.(*stationv1alpha1.Machine)
				return before.Status.Entry.HostKeyFingerprint != after.Status.Entry.HostKeyFingerprint
			},
		})).
		Complete(r)
}

// memberID is the ID of a node in the network: the key of its member, and its name in links and documents.
func memberID(clusterID, nodeName string) string { return clusterID + "/" + nodeName }

// Reconcile answers every enrollment. station-api writes admissions while this
// runs; losing such a race is not an error, the network is computed again.
func (r *NetworkReconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	if req.NamespacedName != r.network {
		return reconcile.Result{}, nil
	}
	result, err := r.reconcile(ctx)
	if apierrors.IsConflict(err) {
		return reconcile.Result{Requeue: true}, nil
	}
	return result, err
}

func (r *NetworkReconciler) reconcile(ctx context.Context) (reconcile.Result, error) {
	var siteNetwork stationv1alpha1.SiteNetwork
	if err := r.reader.Get(ctx, r.network, &siteNetwork); apierrors.IsNotFound(err) {
		return reconcile.Result{}, nil
	} else if err != nil {
		return reconcile.Result{}, fmt.Errorf("read SiteNetwork: %w", err)
	}
	var enrollments stationv1alpha1.NetworkEnrollmentList
	if err := r.reader.List(ctx, &enrollments); err != nil {
		return reconcile.Result{}, fmt.Errorf("list NetworkEnrollments: %w", err)
	}
	var admissionList stationv1alpha1.NodeAdmissionList
	if err := r.reader.List(ctx, &admissionList); err != nil {
		return reconcile.Result{}, fmt.Errorf("list NodeAdmissions: %w", err)
	}
	slices.SortFunc(admissionList.Items, func(a, b stationv1alpha1.NodeAdmission) int {
		return strings.Compare(memberID(a.Spec.ClusterID, a.Name), memberID(b.Spec.ClusterID, b.Name))
	})
	slices.SortFunc(enrollments.Items, func(a, b stationv1alpha1.NetworkEnrollment) int {
		return strings.Compare(memberID(a.Spec.ClusterID, a.Name), memberID(b.Spec.ClusterID, b.Name))
	})
	spec := siteNetwork.Spec
	// The network does not wait for a credential that cannot be kept; it is tried again with the next pass.
	if err := r.keepMemberCredentials(ctx, spec); err != nil {
		log.FromContext(ctx).Error(err, "keep the member credentials")
	}
	topology, sites, err := r.topology(ctx, spec)
	if err != nil {
		return reconcile.Result{}, err
	}
	nodes, err := r.allocateAddresses(ctx, spec, admissionList.Items)
	if err != nil {
		return reconcile.Result{}, err
	}
	pass := &networkPass{spec: spec, sites: sites, nodes: nodes, members: newNetworkMembers()}
	pass.enrollmentMembers(enrollments.Items)
	pass.declaredMembers()
	r.admissionMembers(pass)
	slices.SortFunc(pass.members.list, func(a, b network.Member) int { return strings.Compare(a.ID, b.ID) })
	now := r.now()
	answers := pass.compute(topology, siteNetwork.Status, now)
	if err := r.answerEnrollments(ctx, pass, enrollments.Items); err != nil {
		return reconcile.Result{}, err
	}
	if err := r.answerAdmissions(ctx, pass, answers); err != nil {
		return reconcile.Result{}, err
	}
	return reconcile.Result{RequeueAfter: linkInterval}, r.writeStatus(ctx, &siteNetwork, answers, now)
}

// writeStatus writes the SiteNetwork's status with its conditions, and the
// Gateway relay's where a site has discovery, if it changed.
func (r *NetworkReconciler) writeStatus(
	ctx context.Context, siteNetwork *stationv1alpha1.SiteNetwork, answers networkAnswers, now time.Time,
) error {
	status, conditions := answers.status, answers.conditions
	if relay, enabled := r.gatewayRelayCondition(ctx, siteNetwork.Spec); enabled {
		conditions = append(conditions, relay)
	} else {
		apimeta.RemoveStatusCondition(&status.Conditions, "GatewayRelayReady")
	}
	status.ObservedGeneration = siteNetwork.Generation
	for _, condition := range conditions {
		condition.ObservedGeneration = siteNetwork.Generation
		condition.LastTransitionTime = metav1.NewTime(now)
		apimeta.SetStatusCondition(&status.Conditions, condition)
	}
	if reflect.DeepEqual(status, siteNetwork.Status) {
		return nil
	}
	siteNetwork.Status = status
	if err := r.client.Status().Update(ctx, siteNetwork); err != nil {
		return fmt.Errorf("update SiteNetwork status: %w", err)
	}
	return nil
}

// answerEnrollments writes every enrollment's answer that changed.
func (r *NetworkReconciler) answerEnrollments(
	ctx context.Context, pass *networkPass, enrollments []stationv1alpha1.NetworkEnrollment,
) error {
	for i := range enrollments {
		enrollment := &enrollments[i]
		answer := pass.members.answerOf[memberID(enrollment.Spec.ClusterID, enrollment.Name)]
		// The report, the node's state and its clock are their writers', who write them
		// with every heartbeat: the answer carries them as they are, and the
		// patch holds the network's fields alone, whatever version the record has.
		answer.Observation, answer.Node, answer.Clock = enrollment.Status.Observation, enrollment.Status.Node, enrollment.Status.Clock
		if reflect.DeepEqual(*answer, enrollment.Status) {
			continue
		}
		base := enrollment.DeepCopy()
		enrollment.Status = *answer
		if err := r.client.Status().Patch(ctx, enrollment, client.MergeFrom(base)); err != nil {
			return fmt.Errorf("answer NetworkEnrollment %s/%s: %w", enrollment.Namespace, enrollment.Name, err)
		}
	}
	return nil
}
