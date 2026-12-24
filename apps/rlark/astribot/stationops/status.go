package stationops

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"

	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
)

type OperationStatus struct {
	Reads    ReadRoutes
	Commands coreclient.ConfigMapInterface
	Results  ExecutionJournal
}

func (h OperationStatus) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/station/stations/{name}/operations/{id}", h.status)
}

func (h OperationStatus) status(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	request := Request{ID: r.PathValue("id"), Target: requestedTarget(r)}
	if !request.valid() {
		http.Error(w, "invalid station operation", http.StatusBadRequest)
		return
	}
	record, err := h.Commands.Get(ctx, commandName(request), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "operation status unavailable", http.StatusServiceUnavailable)
		return
	}
	command, issued, recorded := readCommand(record)
	if !recorded || command.Request != request || command.Actor != actorOf(ctx) {
		http.NotFound(w, r)
		return
	}
	_, client, err := h.Reads.lookup(r)
	if err != nil && !errors.Is(err, ErrTarget) {
		respondLookup(w, err)
		return
	}
	state := targetChanged
	if err == nil {
		state, err = h.state(ctx, client.CoreV1().Nodes(), command, issued)
		if err != nil {
			http.Error(w, "operation status unavailable", http.StatusServiceUnavailable)
			return
		}
	}
	httpjson.Write(w, http.StatusOK, map[string]string{"state": state})
}

// targetChanged is the state of a command whose Node is another robot's by now, or gone.
const targetChanged = "target-changed"

// state is what became of a command: what the device reports, or else how far its delivery is.
func (h OperationStatus) state(ctx context.Context, nodes coreclient.NodeInterface, command Command, issued time.Time) (string, error) {
	node, err := nodes.Get(ctx, command.Name, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	if string(node.UID) != command.NodeUID || node.DeletionTimestamp != nil {
		return targetChanged, nil
	}
	if observed := observedOperation(command, issued, node); observed != "" {
		return observed, nil
	}
	delivery, err := h.Results.Lookup(ctx, command.Request)
	if err != nil {
		return "", err
	}
	return deliveredOperation(command, issued, delivery), nil
}

// deliveredOperation is the state of a command the device has not reported on yet.
func deliveredOperation(command Command, issued time.Time, delivery ExecutionState) string {
	window := time.Minute
	if command.Kind == "machine-restart" {
		window = 5 * time.Minute
	}
	switch {
	case delivery == ExecutionRefused:
		return "refused"
	// The dispatcher no longer sends it. A hold is not the dispatcher's to claim: it never has a result.
	case delivery == ExecutionPending && command.Kind != "pose-hold" && time.Since(issued) > time.Minute:
		return "expired"
	case time.Since(issued) > window:
		return "observation-timeout"
	case delivery == ExecutionSucceeded:
		return "delivered"
	}
	return "queued"
}

// observedOperation is the state the device reports of a command, or "" while it has not.
func observedOperation(command Command, issued time.Time, node *corev1.Node) string {
	switch command.Kind {
	case "power":
		if node.Annotations["station.rlark.io/operator-power-applied"] == command.Value+"."+strconv.FormatInt(issued.UnixMilli(), 10) {
			return "completed"
		}
	case "machine-restart":
		token := restartToken(command.NodeUID, command.ID)
		if node.Labels[restartCompletedLabel] == token {
			return "completed"
		}
		if node.Labels[restartExpiredLabel] == token {
			return "expired"
		}
	case "pose-hold":
		return observedHold(command, node.Annotations["station.rlark.io/operator-hold-report"])
	case "pose":
		if node.Annotations["station.rlark.io/operator-stop-applied"] == "stop."+strconv.FormatInt(issued.UnixMilli(), 10) {
			return "completed"
		}
	}
	return ""
}

func observedHold(command Command, report string) string {
	var observation struct {
		ID    string `json:"request_id"`
		Phase string `json:"phase"`
	}
	if json.Unmarshal([]byte(report), &observation) != nil || observation.ID != command.ID {
		return ""
	}
	switch observation.Phase {
	case "arrived":
		return "completed"
	case "moving", "stopping", "stopped", "failed", "refused":
		return observation.Phase
	}
	return ""
}
