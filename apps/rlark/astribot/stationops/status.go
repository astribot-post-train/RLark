package stationops

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	coreclient "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/utils/ptr"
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
	actor, _ := ctx.Value(actorKey{}).(string)
	if !request.valid() || actor == "" {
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
	command, issued, recorded := issuedCommand(record)
	if !recorded || command.Request != request || command.Actor != actor {
		http.NotFound(w, r)
		return
	}
	_, client, err := h.Reads.lookup(r)
	if errors.Is(err, ErrTarget) {
		writeJSON(w, http.StatusOK, map[string]string{"state": "target-changed"})
		return
	}
	if err != nil {
		respondLookup(w, err)
		return
	}
	node, err := client.CoreV1().Nodes().Get(ctx, request.Name, metav1.GetOptions{})
	if err != nil {
		http.Error(w, "operation status unavailable", http.StatusServiceUnavailable)
		return
	}
	if string(node.UID) != request.NodeUID || node.DeletionTimestamp != nil {
		writeJSON(w, http.StatusOK, map[string]string{"state": "target-changed"})
		return
	}
	state := observedOperation(command, issued, node)
	if state == "" {
		delivery, err := h.Results.Lookup(ctx, request)
		if err != nil {
			http.Error(w, "operation status unavailable", http.StatusServiceUnavailable)
			return
		}
		state = deliveredOperation(command, issued, delivery)
	}
	writeJSON(w, http.StatusOK, map[string]string{"state": state})
}

// issuedCommand reads a command's immutable record, and when it was issued.
func issuedCommand(record *corev1.ConfigMap) (command Command, issued time.Time, ok bool) {
	issued, err := time.Parse(time.RFC3339Nano, record.Data[issuedDataKey])
	ok = err == nil && ptr.Deref(record.Immutable, false) && json.Unmarshal([]byte(record.Data[commandDataKey]), &command) == nil
	return command, issued, ok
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
