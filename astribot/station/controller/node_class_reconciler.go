package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/manager"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

const (
	// nodeClassLabelsAnnotation lists, on a management Node, the label keys
	// its class gave it, so that a key the class drops is taken off again.
	nodeClassLabelsAnnotation = "station.rlark.io/node-class-labels"
	// stationLabel is the robot Station a node stands at: its number in three digits, or a name.
	stationLabel = "rlark.io/station"
)

// NodeClassReconciler keeps every node of a class at what the class declares
// now, not at what it declared when the node came in: the admission, which a
// machine installed anew registers with, and the labels of the management
// Node, which the cluster agent carries to the cluster's node and puts back
// when they are changed there. Taints are only what a node registers with.
type NodeClassReconciler struct {
	Client client.Client
	Reader client.Reader
}

func (r *NodeClassReconciler) SetupWithManager(mgr manager.Manager) error {
	ofClass := handler.EnqueueRequestsFromMapFunc(func(_ context.Context, object client.Object) []reconcile.Request {
		if class := object.(*stationv1alpha1.NodeAdmission).Spec.NodeClass; class != "" {
			return []reconcile.Request{{NamespacedName: types.NamespacedName{Name: class}}}
		}
		return nil
	})
	return ctrl.NewControllerManagedBy(mgr).Named("node-class").
		For(&stationv1alpha1.NodeClass{}).
		Watches(&stationv1alpha1.NodeAdmission{}, ofClass).
		Complete(r)
}

func (r *NodeClassReconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	var class stationv1alpha1.NodeClass
	if err := r.Reader.Get(ctx, types.NamespacedName{Name: req.Name}, &class); apierrors.IsNotFound(err) {
		// Its nodes stay as they are; a class is removed when none are left.
		return reconcile.Result{}, nil
	} else if err != nil {
		return reconcile.Result{}, fmt.Errorf("read NodeClass %s: %w", req.Name, err)
	}
	var admissions stationv1alpha1.NodeAdmissionList
	if err := r.Reader.List(ctx, &admissions); err != nil {
		return reconcile.Result{}, fmt.Errorf("list the NodeAdmissions of NodeClass %s: %w", class.Name, err)
	}
	if kind, _ := effectiveNodeClassIdentity(&class); kind == string(stationv1alpha1.MachineCategoryRobot) {
		if err := r.giveStations(ctx, &class, admissions.Items); err != nil {
			return reconcile.Result{}, err
		}
	}
	for i := range admissions.Items {
		admission := &admissions.Items[i]
		if admission.Spec.NodeClass != class.Name {
			continue
		}
		wanted := classLabels(&class, admission)
		if !reflect.DeepEqual(admission.Spec.Labels, wanted) || !reflect.DeepEqual(admission.Spec.Taints, class.Spec.Taints) {
			admission.Spec.Labels, admission.Spec.Taints = wanted, class.Spec.Taints
			if err := r.Client.Update(ctx, admission); err != nil {
				return reconcile.Result{}, fmt.Errorf("bring NodeAdmission %s/%s to NodeClass %s: %w", admission.Namespace, admission.Name, class.Name, err)
			}
		}
		if err := r.labelNode(ctx, &class, admission); err != nil {
			return reconcile.Result{}, err
		}
	}
	// A label changed by hand on a management Node is put back at the next pass.
	return reconcile.Result{RequeueAfter: 5 * time.Minute}, nil
}

// ownLabels are the keys of the labels the machine has values of its own for:
// its number, a body that is not the usual one.
func ownLabels(admission *stationv1alpha1.NodeAdmission) []string {
	return strings.FieldsFunc(admission.Annotations[machineLabelsAnnotation], func(r rune) bool { return r == ',' })
}

// setOwnLabel gives the machine a value of its own for a label, which its class leaves alone.
func setOwnLabel(admission *stationv1alpha1.NodeAdmission, key, value string) {
	if admission.Spec.Labels == nil {
		admission.Spec.Labels = map[string]string{}
	}
	admission.Spec.Labels[key] = value
	own := append(ownLabels(admission), key)
	slices.Sort(own)
	metav1.SetMetaDataAnnotation(&admission.ObjectMeta, machineLabelsAnnotation, strings.Join(slices.Compact(own), ","))
}

// classLabels are the class's labels with the machine's own over them.
func classLabels(class *stationv1alpha1.NodeClass, admission *stationv1alpha1.NodeAdmission) map[string]string {
	own := ownLabels(admission)
	labels := map[string]string{}
	for key, value := range admission.Spec.Labels {
		if slices.Contains(own, key) {
			labels[key] = value
		}
	}
	for key, value := range class.Spec.Labels {
		if !slices.Contains(own, key) {
			labels[key] = value
		}
	}
	return labels
}

// labelNode brings the admission's labels, and the name the class shows a node
// under, to its management Node, once the machine has joined.
func (r *NodeClassReconciler) labelNode(ctx context.Context, class *stationv1alpha1.NodeClass, admission *stationv1alpha1.NodeAdmission) error {
	node := managementNode(admission.Spec.ClusterID, admission.Name)
	if err := r.Reader.Get(ctx, client.ObjectKeyFromObject(node), node); apierrors.IsNotFound(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("read RLark Node %s/%s: %w", admission.Spec.ClusterID, admission.Name, err)
	}
	given := node.Annotations[nodeClassLabelsAnnotation]
	declared := strings.Join(slices.Sorted(maps.Keys(admission.Spec.Labels)), ",")
	labels := labelChanges(node.Labels, admission.Spec.Labels, strings.Split(given, ","))
	shown := ""
	if node.Spec.DisplayName == "" {
		shown = displayName(class, admission.Name)
	}
	if len(labels) == 0 && given == declared && shown == "" {
		return nil
	}
	change := map[string]any{"metadata": map[string]any{"labels": labels, "annotations": map[string]any{nodeClassLabelsAnnotation: declared}}}
	if shown != "" {
		change["spec"] = map[string]any{"displayName": shown}
	}
	patch, _ := json.Marshal(change)
	if err := r.Client.Patch(ctx, node, client.RawPatch(types.MergePatchType, patch)); err != nil {
		return fmt.Errorf("label RLark Node %s/%s as NodeClass %s: %w", admission.Spec.ClusterID, admission.Name, class.Name, err)
	}
	return nil
}

// labelChanges are a merge patch that brings labels to those wanted: nil takes off one that was given and is wanted no more.
func labelChanges(labels, wanted map[string]string, given []string) map[string]any {
	changes := map[string]any{}
	for _, key := range given {
		if _, still := wanted[key]; !still && labels[key] != "" {
			changes[key] = nil
		}
	}
	for key, value := range wanted {
		if labels[key] != value {
			changes[key] = value
		}
	}
	return changes
}

// displayName is what the class shows a node of the name as, empty when it says nothing of it.
func displayName(class *stationv1alpha1.NodeClass, name string) string {
	number, dup, numbered := namedNumber(class, name)
	if !numbered || class.Spec.Naming.DisplayName == "" {
		return ""
	}
	shown := fmt.Sprintf(class.Spec.Naming.DisplayName, number)
	if dup > 1 {
		shown = fmt.Sprintf("%s/%d", shown, dup)
	}
	return shown
}

// namedNumber is the number and duplicate index (1 for plain, 2+ for -2/-3) a node's name carries.
func namedNumber(class *stationv1alpha1.NodeClass, name string) (int, int, bool) {
	if class.Spec.Naming == nil {
		return 0, 0, false
	}
	// fmt.Sscanf reads no more digits than the verb's width: "%02d" reads 33 of 336.
	prefix, rest, _ := strings.Cut(class.Spec.Naming.NodeName, "%")
	_, suffix, _ := strings.Cut(rest, "d")
	base, dup := name, 1
	if i := strings.LastIndex(name, "-"); i > len(prefix) {
		if parsed, err := strconv.Atoi(name[i+1:]); err == nil && parsed > 1 {
			base, dup = name[:i], parsed
		}
	}
	number, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(base, prefix), suffix))
	return number, dup, err == nil && fmt.Sprintf(class.Spec.Naming.NodeName, number) == base
}

// giveStations gives every robot of the class that has none a Station of its
// own in its cluster, as one of the machine's own labels: its node's number in
// three digits while no other admission of the cluster has that, else the
// first free one. A Station changed since (the Gateway's PUT
// nodes/{name}/station) stays. One reconcile at a time: two robots never take
// the same.
func (r *NodeClassReconciler) giveStations(ctx context.Context, class *stationv1alpha1.NodeClass, admissions []stationv1alpha1.NodeAdmission) error {
	taken := map[string]bool{}
	for _, admission := range admissions {
		if station := admission.Spec.Labels[stationLabel]; station != "" {
			taken[admission.Namespace+"/"+station] = true
		}
	}
	for i := range admissions {
		admission := &admissions[i]
		if admission.Spec.NodeClass != class.Name || admission.Spec.Labels[stationLabel] != "" {
			continue
		}
		station := freeStation(class, admission, taken)
		taken[admission.Namespace+"/"+station] = true
		setOwnLabel(admission, stationLabel, station)
		if err := r.Client.Update(ctx, admission); err != nil {
			return fmt.Errorf("give NodeAdmission %s/%s the Station %s: %w", admission.Namespace, admission.Name, station, err)
		}
	}
	return nil
}

// freeStation is the Station of the node's number, or else the first that is
// not taken ("<namespace>/<station>").
func freeStation(class *stationv1alpha1.NodeClass, admission *stationv1alpha1.NodeAdmission, taken map[string]bool) string {
	if number, dup, ok := namedNumber(class, admission.Name); ok {
		station := fmt.Sprintf("%03d", number)
		if dup > 1 {
			station = fmt.Sprintf("%03d-%d", number, dup)
		}
		if !taken[admission.Namespace+"/"+station] {
			return station
		}
	}
	for number := 1; ; number++ {
		if station := fmt.Sprintf("%03d", number); !taken[admission.Namespace+"/"+station] {
			return station
		}
	}
}
