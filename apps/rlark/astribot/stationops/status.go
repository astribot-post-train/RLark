package stationops

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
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
	Results  KubernetesExecutionJournal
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
	station, err := h.Reads.lookup(r)
	if errors.Is(err, ErrTarget) { // the Node is another robot's by now, or gone
		httpjson.Write(w, http.StatusOK, map[string]string{"state": "target-changed"})
		return
	}
	if err != nil {
		respondLookup(w, err)
		return
	}
	state, err := h.state(ctx, station.Node, command, issued)
	if err != nil {
		http.Error(w, "operation status unavailable", http.StatusServiceUnavailable)
		return
	}
	httpjson.Write(w, http.StatusOK, map[string]string{"state": state})
}

// state is what became of a command: what the device reports, or else how far its delivery is.
func (h OperationStatus) state(ctx context.Context, node *corev1.Node, command Command, issued time.Time) (string, error) {
	if observed := observedOperation(command, issued, node); observed != "" {
		return observed, nil
	}
	delivery, err := h.Results.Lookup(ctx, command.Request)
	if err != nil {
		return "", err
	}
	return deliveredOperation(command, issued, delivery), nil
}

// restartObserved is how long a robot has to boot again and report; the other commands are reported by deliveryOver.
const restartObserved = 5 * time.Minute

// deliveredOperation is the state of a command the device has not reported on yet.
func deliveredOperation(command Command, issued time.Time, delivery ExecutionState) string {
	window := deliveryOver
	if command.Kind == kindRestart {
		window = restartObserved
	}
	switch {
	case delivery == ExecutionRefused:
		return "refused"
	// The dispatcher no longer sends it. A hold is not the dispatcher's to claim: it never has a result.
	case delivery == ExecutionPending && command.Kind != kindHold && time.Since(issued) > deliveryOver:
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
	case kindPower:
		if node.Annotations["station.rlark.io/operator-power-applied"] == timedValue(command.Value, issued) {
			return "completed"
		}
	case kindRestart:
		token := restartToken(command.NodeUID, command.ID)
		if node.Labels[restartCompletedLabel] == token {
			return "completed"
		}
		if node.Labels[restartExpiredLabel] == token {
			return "expired"
		}
	case kindHold:
		return observedHold(command, node.Annotations["station.rlark.io/operator-hold-report"])
	case kindPose:
		if node.Annotations["station.rlark.io/operator-stop-applied"] == timedValue(command.Value, issued) {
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
