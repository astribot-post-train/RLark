package stationops

import (
	"cmp"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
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
	station, err := h.lookup(r)
	if err != nil {
		respondLookup(w, err)
		return
	}
	labels := station.Node.Labels
	httpjson.Write(w, http.StatusOK, map[string]string{
		"name": station.Name, "node_uid": station.NodeUID, "cluster_id": station.ClusterID,
		"model": labels[stationv1alpha1.RobotModelLabel], "power_state": labels[stations.RobotPowerStateLabel],
	})
}

func requestedTarget(r *http.Request) Target {
	query := r.URL.Query()
	return Target{ClusterID: query.Get("cluster_id"), Name: r.PathValue("name"), NodeUID: query.Get("node_uid")}
}

// lookup verifies the station a request names. The camera requests of the console (lib/cameraRequests.ts) and rlarkctl
// name its cluster by the agent namespace, which is that cluster's alone.
func (h ReadRoutes) lookup(r *http.Request) (Station, error) {
	target, namespace := requestedTarget(r), r.URL.Query().Get("namespace")
	for _, name := range []string{cmp.Or(target.ClusterID, namespace), target.Name, target.NodeUID} {
		if len(validation.IsDNS1123Subdomain(name)) != 0 {
			return Station{}, ErrTarget
		}
	}
	return h.Targets.station(r.Context(), target, namespace)
}

func respondLookup(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrTarget) {
		http.Error(w, "station target unavailable or replaced", http.StatusConflict)
		return
	}
	http.Error(w, "station data unavailable", http.StatusServiceUnavailable)
}
