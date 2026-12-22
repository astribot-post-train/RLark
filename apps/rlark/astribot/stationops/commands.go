package stationops

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"golang.org/x/sync/errgroup"
	"k8s.io/apimachinery/pkg/util/validation"
)

var (
	ErrTarget   = errors.New("station target no longer matches the requested robot")
	ErrConflict = errors.New("request ID already used for a different command")

	errStale          = conflictError("the earlier command of this request ID is too old to be delivered; ask again")
	errRestartPending = conflictError("an earlier restart of this robot is still pending")
	errHoldLive       = conflictError("another hold of this robot is still live")
	errHoldEnded      = conflictError("this hold is not live any more; begin a new one")
)

// conflictError is an ErrConflict whose reason is not a reused request ID.
type conflictError string

func (e conflictError) Error() string        { return string(e) }
func (e conflictError) Is(target error) bool { return target == ErrConflict }

// A batch of robots is taken a few at a time, and answered within the gateway's
// 15 s write timeout: a robot not reached by then is answered 503.
const (
	batchConcurrency = 16
	batchTimeout     = 10 * time.Second
)

type Target struct {
	ClusterID string `json:"cluster_id"`
	Name      string `json:"name"`
	NodeUID   string `json:"node_uid"`
}

type Request struct {
	Target
	ID string `json:"request_id"`
}

type Command struct {
	Request
	Kind  string `json:"kind"`
	Value string `json:"value,omitempty"`
	Actor string `json:"actor"`
}

// TargetResolver resolves only a live robot whose enrollment is owned by the
// supplied member cluster. The returned namespace is server-owned.
type TargetResolver interface {
	Resolve(context.Context, Target) (string, error)
}

// Journal creates a durable operation using the cluster ID, node instance
// and request ID as its key. It returns the recorded result on retries and
// rejects requests whose contents differ from the existing record.
type Journal interface {
	Submit(context.Context, Command, time.Time) (created bool, err error)
}

type CommandRoutes struct {
	Targets  TargetResolver
	Journal  Journal
	Restarts Journal
	Holds    Holds
}

type receipt struct {
	Request
	Status  int    `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Created bool   `json:"created"`
}

func (h CommandRoutes) Register(mux *http.ServeMux) {
	const root = "/api/v1/rlinf.io/v1alpha1"
	mux.HandleFunc("PUT "+root+"/robots/power", h.power)
	mux.HandleFunc("POST "+root+"/robots/pose", h.pose)
	mux.HandleFunc("POST "+root+"/nodes/{name}/machine-restart", h.restart)
}

func (h CommandRoutes) power(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Desired string     `json:"desired"`
		Robots  []*Request `json:"robots"`
	}
	if !decode(w, r, &input) || input.Desired != "off" && input.Desired != "powered" && input.Desired != "ready" {
		http.Error(w, "invalid power request", http.StatusBadRequest)
		return
	}
	h.batch(w, r, "power", input.Desired, input.Robots)
}

func (h CommandRoutes) pose(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Action string     `json:"action"`
		Robots []*Request `json:"robots"`
	}
	if !decode(w, r, &input) {
		http.Error(w, "invalid pose request", http.StatusBadRequest)
		return
	}
	switch input.Action {
	case "stop":
		h.batch(w, r, "pose", input.Action, input.Robots)
	case "hold-begin", "hold-renew", "hold-release":
		h.hold(w, r, input.Action, input.Robots)
	default:
		http.Error(w, "home requires a live hold", http.StatusBadRequest)
	}
}

func (h CommandRoutes) hold(w http.ResponseWriter, r *http.Request, action string, robots []*Request) {
	if len(robots) != 1 || robots[0] == nil || !robots[0].valid() || len(robots[0].ID) > 32 {
		http.Error(w, "one valid robot and hold ID required", http.StatusBadRequest)
		return
	}
	request := *robots[0]
	actor, _ := r.Context().Value(actorKey{}).(string)
	now := time.Now()
	result := receipt{Request: request, Status: http.StatusServiceUnavailable}
	if actor == "" {
		writeJSON(w, result.Status, result)
		return
	}
	_, err := h.Targets.Resolve(r.Context(), request.Target)
	if err == nil && action == "hold-begin" {
		var created bool
		created, err = h.Journal.Submit(r.Context(), Command{Request: request, Kind: "pose-hold", Actor: actor}, now.UTC())
		if err == nil && !created {
			err = ErrConflict
		}
	}
	if err == nil {
		err = h.Holds.Update(r.Context(), request, actor, action, now)
	}
	switch {
	case errors.Is(err, ErrTarget), errors.Is(err, ErrConflict):
		result.Status, result.Reason = http.StatusConflict, err.Error()
	case err == nil:
		result.Status, result.Created = http.StatusAccepted, action == "hold-begin"
	}
	writeJSON(w, result.Status, result)
}

func (h CommandRoutes) batch(w http.ResponseWriter, r *http.Request, kind, value string, requests []*Request) {
	if len(requests) == 0 || len(requests) > 100 {
		http.Error(w, "expected between one and 100 robot targets", http.StatusBadRequest)
		return
	}
	for _, request := range requests {
		if request == nil || !request.valid() {
			http.Error(w, "invalid robot target or request ID", http.StatusBadRequest)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), batchTimeout)
	defer cancel()
	r = r.WithContext(ctx)
	results := make([]receipt, len(requests))
	var group errgroup.Group
	group.SetLimit(batchConcurrency)
	for i, request := range requests {
		group.Go(func() error {
			results[i] = h.submit(r, *request, kind, value, "")
			return nil
		})
	}
	_ = group.Wait()
	writeJSON(w, http.StatusOK, results)
}

func (h CommandRoutes) restart(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ClusterID string `json:"cluster_id"`
		NodeUID   string `json:"node_uid"`
		ID        string `json:"request_id"`
	}
	if !decode(w, r, &input) {
		http.Error(w, "invalid restart request", http.StatusBadRequest)
		return
	}
	request := Request{ID: input.ID, Target: Target{ClusterID: input.ClusterID, Name: r.PathValue("name"), NodeUID: input.NodeUID}}
	namespace := r.URL.Query().Get("namespace")
	if !request.valid() || len(validation.IsDNS1123Label(namespace)) != 0 {
		http.Error(w, "invalid robot target, namespace or request ID", http.StatusBadRequest)
		return
	}
	result := h.submit(r, request, "machine-restart", "", namespace)
	writeJSON(w, result.Status, result)
}

func (request Request) valid() bool {
	return len(validation.IsDNS1123Subdomain(request.ClusterID)) == 0 &&
		len(validation.IsDNS1123Subdomain(request.Name)) == 0 &&
		len(validation.IsDNS1123Subdomain(request.NodeUID)) == 0 &&
		len(validation.IsDNS1123Label(request.ID)) == 0
}

func (h CommandRoutes) submit(r *http.Request, request Request, kind, value, namespace string) receipt {
	result := receipt{Request: request, Status: http.StatusServiceUnavailable, Reason: "station operations unavailable"}
	actor, _ := r.Context().Value(actorKey{}).(string)
	if actor == "" {
		return result
	}
	owner, err := h.Targets.Resolve(r.Context(), request.Target)
	if errors.Is(err, ErrTarget) || err == nil && (owner == "" || namespace != "" && namespace != owner) {
		result.Status, result.Reason = http.StatusConflict, ErrTarget.Error()
		return result
	}
	if err != nil {
		return result
	}
	journal := h.Journal
	if kind == "machine-restart" {
		journal = h.Restarts
	}
	created, err := journal.Submit(r.Context(), Command{Request: request, Kind: kind, Value: value, Actor: actor}, time.Now().UTC())
	switch {
	case errors.Is(err, ErrConflict), errors.Is(err, ErrTarget):
		result.Status, result.Reason = http.StatusConflict, err.Error()
	case err == nil:
		result.Status, result.Reason, result.Created = http.StatusAccepted, "", created
	}
	return result
}

func decode(w http.ResponseWriter, r *http.Request, input any) bool {
	parser := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	parser.DisallowUnknownFields()
	if err := parser.Decode(input); err != nil {
		return false
	}
	var extra json.RawMessage
	return parser.Decode(&extra) == io.EOF
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
