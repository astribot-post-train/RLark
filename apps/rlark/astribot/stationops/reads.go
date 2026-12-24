package stationops

import (
	"encoding/base64"
	"errors"
	"net/http"
	"slices"
	"strconv"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/kubernetes"

	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
)

const nodesPath = "/api/v1/rlinf.io/v1alpha1/nodes"

type ReadRoutes struct {
	Targets KubernetesTargets
}

func (h ReadRoutes) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/clusters", h.clusters)
	// The collections of site nodes and nodes are open to robot operators as well; each lists the same stations.
	mux.HandleFunc("GET /api/v1/site-nodes", h.stations)
	mux.HandleFunc("GET /api/v1/station/stations", h.stations)
	mux.HandleFunc("GET /api/v1/station/summary", h.summary)
	mux.HandleFunc("GET /api/v1/station/stations/{name}/body-state", h.body)
	mux.HandleFunc("GET "+nodesPath, h.stations)
	mux.HandleFunc("GET "+nodesPath+"/{name}", h.node)
	mux.HandleFunc("GET "+nodesPath+"/{name}/cameras", h.camera)
	mux.HandleFunc("GET "+nodesPath+"/{name}/cameras/{view}", h.camera)
	mux.HandleFunc("GET "+nodesPath+"/{name}/cameras/{view}/stream", h.cameraStream)
}

func (h ReadRoutes) clusters(w http.ResponseWriter, r *http.Request) {
	result, err := h.Targets.members(r.Context())
	if err != nil {
		http.Error(w, "station cluster inventory unavailable", http.StatusServiceUnavailable)
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]any{"data": result})
}

func (h ReadRoutes) stations(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	limit := 100
	if query.Has("limit") {
		limit, _ = strconv.Atoi(query.Get("limit"))
	}
	if limit < 1 || limit > 250 {
		http.Error(w, "invalid station page size", http.StatusBadRequest)
		return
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
	httpjson.Write(w, http.StatusOK, pageAfter(stations, string(cursor), limit))
}

type stationPage struct {
	Items    []stationView `json:"items"`
	Continue string        `json:"continue,omitempty"`
}

// pageAfter is the next page of the ordered stations after the one the cursor names.
func pageAfter(stations []stationView, cursor string, limit int) stationPage {
	first := 0
	for first < len(stations) && stationOrder(stations[first]) <= cursor {
		first++
	}
	last := min(len(stations), first+limit)
	page := stationPage{Items: stations[first:last]}
	if last < len(stations) {
		page.Continue = base64.RawURLEncoding.EncodeToString([]byte(stationOrder(stations[last-1])))
	}
	return page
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
	httpjson.Write(w, http.StatusOK, map[string]any{"total": len(list), "byPhase": states})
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
	httpjson.Write(w, http.StatusOK, map[string]string{
		"name": node.Name, "node_uid": string(node.UID), "cluster_id": target.ClusterID,
		"model": node.Labels[stations.RobotModelLabel], "power_state": node.Labels[stations.RobotPowerStateLabel],
	})
}

func requestedTarget(r *http.Request) Target {
	query := r.URL.Query()
	return Target{ClusterID: query.Get("cluster_id"), Name: r.PathValue("name"), NodeUID: query.Get("node_uid")}
}

// lookup resolves the station a request names and opens its cluster.
func (h ReadRoutes) lookup(r *http.Request) (Target, kubernetes.Interface, error) {
	target := requestedTarget(r)
	// The console's camera requests (lib/cameras.ts) name the cluster by its agent namespace only.
	namespace := r.URL.Query().Get("namespace")
	if target.ClusterID == "" && namespace != "" {
		members, err := h.Targets.members(r.Context())
		if err != nil {
			return Target{}, nil, err
		}
		if i := slices.IndexFunc(members, func(cluster member) bool { return cluster.Namespace == namespace }); i >= 0 {
			target.ClusterID = members[i].ID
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
