package machinerequest

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// HolderRequest is who is to hold a robot: its vendor's software or RLark.
type HolderRequest struct {
	Holder  string `json:"holder"`
	Offline bool   `json:"offline"`
}

// Validate refuses a holder there is not, and an offline takeover.
func (r HolderRequest) Validate() *refuse.Refusal {
	if !slices.Contains([]string{stationv1alpha1.RobotHeldVendor, stationv1alpha1.RobotHeldRLark}, r.Holder) {
		return refuse.Invalid("holder must be vendor or rlark")
	}
	if r.Offline && r.Holder != stationv1alpha1.RobotHeldVendor {
		return refuse.Invalid("only a return is offline")
	}
	return nil
}

// JoinedAs is the Machine joined as the node of the namespace's cluster, nil when there is none.
func (s Service) JoinedAs(ctx context.Context, nodeName, namespace string) (*stationv1alpha1.Machine, *refuse.Refusal) {
	machines, err := s.Machines.List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, refuse.Unavailable(refuse.MachineRequestFailed)
	}
	for i := range machines.Items {
		machine, err := typedobject.Decode[stationv1alpha1.Machine](&machines.Items[i])
		if err != nil || machine.Status.NodeName != nodeName || machine.Status.ClusterID == "" {
			continue
		}
		agent, refused := s.AgentNamespace(ctx, machine.Status.ClusterID)
		if refused != nil {
			return nil, refused
		}
		if agent == namespace {
			return &machine, nil
		}
	}
	return nil, nil
}

// SetHolder writes on the robot's Machine who is to hold it; asked is false when that is who holds it already.
func (s Service) SetHolder(
	ctx context.Context, nodeName, namespace string, request HolderRequest, actor string,
) (asked bool, refused *refuse.Refusal) {
	joined, refused := s.JoinedAs(ctx, nodeName, namespace)
	if refused != nil {
		return false, refused
	}
	if joined == nil {
		return false, &refuse.Refusal{
			Status: http.StatusNotFound, AnswerReason: "NoMachine", Message: "no robot joined from the list of machines is this node",
		}
	}
	var was string
	rule := func(machine *stationv1alpha1.Machine) (change map[string]any, refused *refuse.Refusal) {
		change, was, refused = s.holderChange(ctx, machine, namespace, request, actor)
		asked = change != nil
		return change, refused
	}
	_, refused, err := changeSpec(ctx, s.Machines, *joined, rule)
	if refused != nil || !asked {
		return false, refused
	}
	log.FromContext(ctx).WithName("audit").Info("robot holder", "action", "set", "actor", actor, "namespace", namespace,
		"node", nodeName, "was", was, "now", request.Holder, "offline", request.Offline, "set", err == nil)
	if apierrors.IsConflict(err) {
		return false, refuse.ConflictFor("ChangedMeanwhile", "the robot changed meanwhile; try again")
	}
	if err != nil {
		return false, refuse.Unavailable(refuse.MachineRequestFailed)
	}
	return true, nil
}

// holderChange is what the request changes of the Machine's spec, nil when the robot is held as asked already, and who
// holds it now.
func (s Service) holderChange(
	ctx context.Context, machine *stationv1alpha1.Machine, namespace string, request HolderRequest, actor string,
) (change map[string]any, was string, refused *refuse.Refusal) {
	was, stopped, refused := s.holder(ctx, machine, namespace)
	if refused != nil || was == request.Holder && !stopped {
		return nil, was, refused
	}
	admit := map[string]any{
		// Without an admission, the cluster the robot is to change hands in is the one it joined.
		"clusterID": cmp.Or(admitOf(machine).ClusterID, machine.Status.ClusterID),
		"holder":    request.Holder, "offline": request.Offline,
		"requestedBy": actor, "requestedAt": time.Now().UTC().Format(time.RFC3339),
	}
	return map[string]any{"admit": admit}, was, nil
}

// holder is who holds the robot, and whether its last change of hands stopped; refused while one is under way or when
// nobody ever held it. A Machine without an admission (its change of hands was withdrawn, or it joined before robots
// could change hands) is held as its NodeAdmission says, as station-controller reads it too.
func (s Service) holder(
	ctx context.Context, machine *stationv1alpha1.Machine, namespace string,
) (holder string, stopped bool, refused *refuse.Refusal) {
	stopped = machine.Status.Problem != ""
	holder = admitOf(machine).Holder
	discovered := machine.Status.Phase == stationv1alpha1.MachineDiscovered
	if holder == "" && !discovered {
		admission, err := typedobject.Get[stationv1alpha1.NodeAdmission](ctx, s.Admissions(namespace), machine.Status.NodeName)
		if err != nil && !apierrors.IsNotFound(err) {
			return "", false, refuse.Unavailable(refuse.AdmissionRequestFailed)
		}
		holder = admission.Spec.Labels[stationv1alpha1.RobotHolderLabel]
	}
	switch {
	case machine.Status.Phase == stationv1alpha1.MachineAdmitted && !stopped:
		return "", false, refuse.ConflictFor("ChangingHands", "the robot is changing hands already")
	case holder == "" || discovered:
		return "", false, refuse.ConflictFor("NoHolder", "the robot did not join held by its vendor or by RLark")
	}
	return holder, stopped, nil
}
