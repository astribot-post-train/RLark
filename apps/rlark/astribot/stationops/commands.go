package stationops

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"golang.org/x/sync/errgroup"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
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

// commandKind is what a command asks of the robot. The dispatcher takes all but a hold, which Holds keeps.
type commandKind string

const (
	kindPower   commandKind = "power"
	kindPose    commandKind = "pose"
	kindHold    commandKind = "pose-hold"
	kindRestart commandKind = "machine-restart"
)

type Command struct {
	Request
	Kind  commandKind `json:"kind"`
	Value string      `json:"value,omitempty"`
	Actor string      `json:"actor"`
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
	Code    string `json:"code,omitempty"` // Reason's, for the operator page to say it in its own words
	Created bool   `json:"created"`
}

// settle writes the outcome of the request into its receipt. An error that is no conflict leaves it unavailable.
func (r *receipt) settle(created bool, err error) {
	switch {
	case err == nil:
		r.Status, r.Reason, r.Code, r.Created = http.StatusAccepted, "", "", created
	case errors.Is(err, ErrTarget):
		r.Status, r.Reason, r.Code = http.StatusConflict, err.Error(), "target-changed"
	case errors.Is(err, ErrConflict):
		r.Status, r.Reason, r.Code = http.StatusConflict, err.Error(), ""
		if err == ErrConflict {
			r.Code = "request-id-reused"
		}
	}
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
	if !decode(w, r, &input) || !slices.Contains(desiredPowers, input.Desired) {
		http.Error(w, "invalid power request", http.StatusBadRequest)
		return
	}
	h.batch(w, r, kindPower, input.Desired, input.Robots)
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
	switch action := holdAction(input.Action); action {
	case "stop":
		h.batch(w, r, kindPose, input.Action, input.Robots)
	case holdBegin, holdRenew, holdRelease:
		h.hold(w, r, action, input.Robots)
	default:
		http.Error(w, "home requires a live hold", http.StatusBadRequest)
	}
}

func (h CommandRoutes) hold(w http.ResponseWriter, r *http.Request, action holdAction, robots []*Request) {
	if len(robots) != 1 || robots[0] == nil || !robots[0].valid() || len(robots[0].ID) > 32 {
		http.Error(w, "one valid robot and hold ID required", http.StatusBadRequest)
		return
	}
	result := receipt{Request: *robots[0], Status: http.StatusServiceUnavailable}
	result.settle(action == holdBegin, h.updateHold(r.Context(), result.Request, action))
	httpjson.Write(w, result.Status, result)
}

// updateHold takes the action on the robot's hold. A hold begins only under a request ID that was never used.
func (h CommandRoutes) updateHold(ctx context.Context, request Request, action holdAction) error {
	actor, now := actorOf(ctx), time.Now()
	if _, err := h.Targets.Resolve(ctx, request.Target); err != nil {
		return err
	}
	if action == holdBegin {
		created, err := h.Journal.Submit(ctx, Command{Request: request, Kind: kindHold, Actor: actor}, now.UTC())
		if err != nil {
			return err
		}
		if !created {
			return ErrConflict
		}
	}
	return h.Holds.Update(ctx, request, actor, action, now)
}

func (h CommandRoutes) batch(w http.ResponseWriter, r *http.Request, kind commandKind, value string, requests []*Request) {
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
	results := make([]receipt, len(requests))
	var group errgroup.Group
	group.SetLimit(batchConcurrency)
	for i, request := range requests {
		group.Go(func() error {
			command := Command{Request: *request, Kind: kind, Value: value, Actor: actorOf(ctx)}
			results[i] = h.submit(ctx, h.Journal, command, "")
			return nil
		})
	}
	_ = group.Wait()
	httpjson.Write(w, http.StatusOK, results)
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
	command := Command{Request: request, Kind: kindRestart, Actor: actorOf(r.Context())}
	result := h.submit(r.Context(), h.Restarts, command, namespace)
	httpjson.Write(w, result.Status, result)
}

func (request Request) valid() bool {
	return len(validation.IsDNS1123Subdomain(request.ClusterID)) == 0 &&
		len(validation.IsDNS1123Subdomain(request.Name)) == 0 &&
		len(validation.IsDNS1123Subdomain(request.NodeUID)) == 0 &&
		len(validation.IsDNS1123Label(request.ID)) == 0
}

// submit is the receipt of a command that was to be journalled for a robot.
func (h CommandRoutes) submit(ctx context.Context, journal Journal, command Command, namespace string) receipt {
	result := receipt{Request: command.Request, Status: http.StatusServiceUnavailable, Reason: "station operations unavailable", Code: "unavailable"}
	result.settle(h.record(ctx, journal, command, namespace))
	return result
}

// record journals a command for a robot, whose agent namespace must be the given one when there is one.
func (h CommandRoutes) record(ctx context.Context, journal Journal, command Command, namespace string) (created bool, err error) {
	owner, err := h.Targets.Resolve(ctx, command.Target)
	if err != nil {
		return false, err
	}
	if namespace != "" && namespace != owner {
		return false, ErrTarget
	}
	return journal.Submit(ctx, command, time.Now().UTC())
}

func decode(w http.ResponseWriter, r *http.Request, input any) bool {
	return httpjson.Decode(w, r, 64<<10, input) == nil
}
