package stationops

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

const nodesPath = "/api/v1/rlinf.io/v1alpha1/nodes"

type ReadRoutes struct {
	Targets KubernetesTargets
}

type stationView struct {
	Metadata struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
		UID       string `json:"uid,omitempty"`
	} `json:"metadata"`
	Spec struct {
		ClusterID string `json:"clusterID"`
		NodeUID   string `json:"nodeUID"`
	} `json:"spec"`
	Status struct {
		Node struct {
			State         string `json:"state"`
			PowerState    string `json:"powerState,omitempty"`
			ControlsReady bool   `json:"controlsReady"`
			HoldReady     bool   `json:"holdReady"`
			RestartReady  bool   `json:"restartReady"`
		} `json:"node"`
	} `json:"status"`
}

type member struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Namespace string `json:"agentNamespace"`
}

func (h ReadRoutes) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/clusters", h.clusters)
	// /api/v1/site-nodes and the nodes collection below list the same stations: the console still calls both.
	mux.HandleFunc("GET /api/v1/site-nodes", h.stations)
	mux.HandleFunc("GET /api/v1/station/stations", h.stations)
	mux.HandleFunc("GET /api/v1/station/summary", h.summary)
	mux.HandleFunc("GET /api/v1/station/stations/{name}/body-state", h.body)
	mux.HandleFunc("GET "+nodesPath, h.stations)
	mux.HandleFunc("GET "+nodesPath+"/{name}", h.node)
	mux.HandleFunc("GET "+nodesPath+"/{name}/cameras", h.camera)
	mux.HandleFunc("GET "+nodesPath+"/{name}/cameras/{view}", h.camera)
	mux.HandleFunc("GET "+nodesPath+"/{name}/cameras/{view}/stream", h.camera)
}

func (h ReadRoutes) clusters(w http.ResponseWriter, r *http.Request) {
	result, err := h.Targets.members(r.Context())
	if err != nil {
		http.Error(w, "station cluster inventory unavailable", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": result})
}

func (h ReadRoutes) inventory(ctx context.Context, filter string) ([]stationView, error) {
	members, err := h.Targets.members(ctx)
	if err != nil {
		return nil, err
	}
	found := filter == ""
	clusterViews := make([][]stationView, len(members))
	group, ctx := errgroup.WithContext(ctx)
	for i, cluster := range members {
		if filter != "" && cluster.ID != filter {
			continue
		}
		found = true
		group.Go(func() error {
			views, err := h.enrollmentViews(ctx, cluster, h.memberNodes(ctx, cluster.ID))
			clusterViews[i] = views
			return err
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrTarget
	}
	result := append([]stationView{}, slices.Concat(clusterViews...)...)
	slices.SortFunc(result, func(a, b stationView) int { return strings.Compare(stationOrder(a), stationOrder(b)) })
	return result, nil
}

// memberNodes reads a cluster's current Nodes; an unreachable member returns an empty map so its enrollments show Offline.
// One that hangs is given up well within the server's 15 s write timeout.
func (h ReadRoutes) memberNodes(ctx context.Context, clusterID string) map[string]*corev1.Node {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	nodes := map[string]*corev1.Node{}
	client, err := h.Targets.Members.MemberClient(ctx, clusterID)
	if err != nil {
		return nodes
	}
	list, err := client.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil || list.GetContinue() != "" {
		return nodes
	}
	for i := range list.Items {
		nodes[list.Items[i].Name] = &list.Items[i]
	}
	return nodes
}

func (h ReadRoutes) enrollmentViews(ctx context.Context, cluster member, nodes map[string]*corev1.Node) ([]stationView, error) {
	resource := h.Targets.Management.Resource(stationidentity.NetworkEnrollmentGVR).Namespace(cluster.Namespace)
	options := metav1.ListOptions{Limit: 250}
	var views []stationView
	for {
		records, err := resource.List(ctx, options)
		if err != nil {
			return nil, err
		}
		for i := range records.Items {
			record, err := typedobject.Decode[stationv1alpha1.NetworkEnrollment](&records.Items[i])
			if err == nil && !record.Spec.Retired && record.DeletionTimestamp == nil && record.Spec.ClusterID == cluster.ID {
				views = append(views, stationViewOf(cluster, &record, nodes[record.Name]))
			}
		}
		if options.Continue = records.GetContinue(); options.Continue == "" {
			return views, nil
		}
	}
}

// stationViewOf is an enrollment as the console shows it: Bound only when its current Node is an
// enrolled, ready S1U that RLark drives; Conflict when the Node was replaced.
func stationViewOf(cluster member, record *stationv1alpha1.NetworkEnrollment, node *corev1.Node) stationView {
	var view stationView
	view.Metadata.Name, view.Metadata.Namespace, view.Metadata.UID = record.Name, cluster.Namespace, string(record.UID)
	view.Spec.ClusterID, view.Spec.NodeUID = cluster.ID, record.Spec.NodeUID
	view.Status.Node.State = "Offline"
	if node == nil || node.DeletionTimestamp != nil {
		return view
	}
	if string(node.UID) != view.Spec.NodeUID {
		view.Status.Node.State = "Conflict"
		return view
	}
	ready := slices.ContainsFunc(node.Status.Conditions, func(c corev1.NodeCondition) bool {
		return c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue
	})
	if record.Status.Phase != stationv1alpha1.NetworkEnrollmentEnrolled || !operableS1U(node) || !ready {
		return view
	}
	view.Status.Node.State = "Bound"
	view.Status.Node.ControlsReady = node.Labels[stationControlReady] == view.Spec.NodeUID
	view.Status.Node.HoldReady = node.Labels[stationHoldReady] == view.Spec.NodeUID
	view.Status.Node.RestartReady = node.Labels[stationRestartReady] == view.Spec.NodeUID
	switch state := node.Labels[stations.RobotPowerStateLabel]; state {
	case "off", "powered", "ready", "estop", "fault":
		view.Status.Node.PowerState = state
	}
	return view
}

func stationOrder(station stationView) string {
	return station.Spec.ClusterID + "/" + station.Metadata.Name
}

func (h ReadRoutes) stations(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	limit := 100
	if query.Has("limit") {
		var err error
		limit, err = strconv.Atoi(query.Get("limit"))
		if err != nil || limit < 1 || limit > 250 {
			http.Error(w, "invalid station page size", http.StatusBadRequest)
			return
		}
	}
	cursor, err := base64.RawURLEncoding.DecodeString(query.Get("continue"))
	if err != nil || len(cursor) > 512 {
		http.Error(w, "invalid station cursor", http.StatusBadRequest)
		return
	}
	stations, err := h.inventory(r.Context(), query.Get("cluster_id"))
	if err != nil {
		respondLookup(w, err)
		return
	}
	first := 0
	for first < len(stations) && stationOrder(stations[first]) <= string(cursor) {
		first++
	}
	last := min(len(stations), first+limit)
	page := struct {
		Items    []stationView `json:"items"`
		Continue string        `json:"continue,omitempty"`
	}{Items: stations[first:last]}
	if last < len(stations) {
		page.Continue = base64.RawURLEncoding.EncodeToString([]byte(stationOrder(stations[last-1])))
	}
	writeJSON(w, http.StatusOK, page)
}

func (h ReadRoutes) summary(w http.ResponseWriter, r *http.Request) {
	list, err := h.inventory(r.Context(), r.URL.Query().Get("cluster_id"))
	if err != nil {
		respondLookup(w, err)
		return
	}
	states := map[string]int{}
	for _, station := range list {
		states[station.Status.Node.State]++
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": len(list), "byPhase": states})
}

func (h ReadRoutes) node(w http.ResponseWriter, r *http.Request) {
	target, client, err := h.lookup(r)
	if err != nil {
		respondLookup(w, err)
		return
	}
	node, err := client.CoreV1().Nodes().Get(r.Context(), target.Name, metav1.GetOptions{})
	if err != nil || string(node.UID) != target.NodeUID || node.DeletionTimestamp != nil {
		respondLookup(w, ErrTarget)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"name": node.Name, "node_uid": string(node.UID), "cluster_id": target.ClusterID,
		"model": node.Labels["rlark.io/robot-model"], "power_state": node.Labels[stations.RobotPowerStateLabel],
	})
}

func (h ReadRoutes) lookup(r *http.Request) (Target, kubernetes.Interface, error) {
	target := Target{ClusterID: r.URL.Query().Get("cluster_id"), Name: r.PathValue("name"), NodeUID: r.URL.Query().Get("node_uid")}
	// The console's camera requests (lib/cameras.ts) name the cluster by its agent namespace only.
	namespace := r.URL.Query().Get("namespace")
	if target.ClusterID == "" && namespace != "" {
		members, err := h.Targets.members(r.Context())
		if err != nil {
			return Target{}, nil, err
		}
		for _, cluster := range members {
			if cluster.Namespace == namespace {
				target.ClusterID = cluster.ID
				break
			}
		}
	}
	if len(validation.IsDNS1123Subdomain(target.ClusterID)) != 0 ||
		len(validation.IsDNS1123Subdomain(target.NodeUID)) != 0 || len(validation.IsDNS1123Subdomain(target.Name)) != 0 {
		return Target{}, nil, ErrTarget
	}
	owner, err := h.Targets.Resolve(r.Context(), target)
	if err != nil {
		return Target{}, nil, err
	}
	if namespace != "" && owner != namespace {
		return Target{}, nil, ErrTarget
	}
	client, err := h.Targets.Members.MemberClient(r.Context(), target.ClusterID)
	return target, client, err
}

func respondLookup(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrTarget) {
		http.Error(w, "station target unavailable or replaced", http.StatusConflict)
		return
	}
	http.Error(w, "station data unavailable", http.StatusServiceUnavailable)
}
