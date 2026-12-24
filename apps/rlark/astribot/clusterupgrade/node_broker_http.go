package clusterupgrade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
)

const NodeImageBrokerPath = "/internal/upgrade/node-image"

type nodeImageRequest struct {
	Cluster  string           `json:"cluster"`
	Executor ExecutorIdentity `json:"executor"`
	Action   NodeImageAction  `json:"action"`
}

func (r nodeImageRequest) valid() bool {
	subdomain := func(name string) bool { return len(validation.IsDNS1123Subdomain(name)) == 0 }
	uid := func(value string) bool { return len(validation.IsDNS1123Label(value)) == 0 }
	return subdomain(r.Cluster) && subdomain(r.Executor.ChildName) && uid(r.Executor.ChildUID) && subdomain(r.Executor.PodName) && uid(r.Executor.PodUID)
}

// ServeHTTP is intended for an internal HTTPS listener. The only credential
// accepted here is the audience-restricted token of the verified member Pod.
func (b NodeImageBroker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != NodeImageBrokerPath || r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	token, hasToken := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if r.TLS == nil || !hasToken || token == "" {
		http.Error(w, "upgrade executor authentication required", http.StatusUnauthorized)
		return
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	var request nodeImageRequest
	if err := decoder.Decode(&request); err != nil || decoder.Decode(new(any)) != io.EOF || !request.valid() {
		http.Error(w, "invalid node image operation", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	result, err := b.Execute(ctx, request.Cluster, request.Executor, token, request.Action)
	if err != nil {
		writeBrokerError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

// brokerRefusals pairs each error the broker reports with the status that
// carries it, so that the executor gets the same error back.
var brokerRefusals = []struct {
	err     error
	status  int
	message string
}{
	{ErrBatchAuthority, http.StatusPreconditionFailed, "member upgrade authority could not be verified"},
	{ErrManagedBaseline, http.StatusUnprocessableEntity, "node Agent baseline has not converged"},
	{ErrUnverifiedExecutor, http.StatusUnauthorized, "upgrade executor authentication failed"},
	{ErrNodeImageGrant, http.StatusForbidden, "no active node image grant"},
	{ErrTargetChanged, http.StatusConflict, "node image operation conflicted"},
}

func writeBrokerError(w http.ResponseWriter, err error) {
	var conflict *LeaseConflict
	switch {
	case apierrors.IsNotFound(err):
		err = ErrNodeImageGrant
	case errors.As(err, &conflict), errors.Is(err, nodeagent.ErrImageDeclarationChanged), apierrors.IsConflict(err):
		err = ErrTargetChanged
	}
	for _, refusal := range brokerRefusals {
		if errors.Is(err, refusal.err) {
			http.Error(w, refusal.message, refusal.status)
			return
		}
	}
	http.Error(w, "node image operation unavailable", http.StatusServiceUnavailable)
}

// readBrokerError is the executor's error for an answer other than 200. A
// status that a proxy or a restarting broker gives is a temporary API error.
func readBrokerError(status int) error {
	for _, refusal := range brokerRefusals {
		if status == refusal.status {
			return refusal.err
		}
	}
	switch status {
	case http.StatusBadGateway, http.StatusInternalServerError, http.StatusServiceUnavailable, http.StatusGatewayTimeout, http.StatusTooManyRequests:
		return apierrors.NewGenericServerResponse(status, "POST", schema.GroupResource{}, "", "node image broker temporarily unavailable", 0, false)
	}
	return fmt.Errorf("node image broker returned HTTP %d", status)
}
