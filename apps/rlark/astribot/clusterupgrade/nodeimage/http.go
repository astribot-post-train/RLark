package nodeimage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/httpjson"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation"
)

const brokerPath = "/internal/upgrade/node-image"

// imageRequest carries the attempt's plan and, once it has recorded one, its
// baseline. The broker refuses to act for an attempt that its grant differs from.
type imageRequest struct {
	Cluster  string                          `json:"cluster"`
	Executor clusterupgrade.ExecutorIdentity `json:"executor"`
	Action   imageAction                     `json:"action"`
	Plan     clusterupgrade.ImagePlan        `json:"plan"`
	Recorded *clusterupgrade.NodeAgentTarget `json:"recorded,omitempty"`
}

func (r imageRequest) agreesWith(grant imageGrant) bool {
	return r.Plan == grant.plan() && (r.Recorded == nil || *r.Recorded == grant.baseline())
}

func (r imageRequest) valid() bool {
	badName := func(name string) bool { return len(validation.IsDNS1123Subdomain(name)) > 0 }
	badUID := func(value string) bool { return len(validation.IsDNS1123Label(value)) > 0 }
	return !slices.ContainsFunc([]string{r.Cluster, r.Executor.ChildName, r.Executor.PodName}, badName) &&
		!slices.ContainsFunc([]string{r.Executor.ChildUID, r.Executor.PodUID}, badUID)
}

// ServeHTTP is served on an internal HTTPS listener only. The only credential
// accepted here is the audience-restricted token of the verified member Pod.
func (b broker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != brokerPath || r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	token, hasToken := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !hasToken || token == "" {
		http.Error(w, "upgrade executor authentication required", http.StatusUnauthorized)
		return
	}
	var request imageRequest
	if httpjson.Decode(w, r, 4096, &request) != nil || !request.valid() {
		http.Error(w, "invalid node image operation", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	result, err := b.Execute(ctx, request, token)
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
	{clusterupgrade.ErrBatchAuthority, http.StatusPreconditionFailed, "member upgrade authority could not be verified"},
	{clusterupgrade.ErrManagedBaseline, http.StatusUnprocessableEntity, "node Agent baseline has not converged"},
	{clusterupgrade.ErrUnverifiedExecutor, http.StatusUnauthorized, "upgrade executor authentication failed"},
	{errNoGrant, http.StatusForbidden, "no active node image grant"},
	{clusterupgrade.ErrTargetChanged, http.StatusConflict, "node image operation conflicted"},
}

func writeBrokerError(w http.ResponseWriter, err error) {
	var conflict *clusterupgrade.LeaseConflict
	switch {
	case apierrors.IsNotFound(err):
		err = errNoGrant
	case errors.As(err, &conflict), errors.Is(err, nodeagent.ErrImageDeclarationChanged), apierrors.IsConflict(err):
		err = clusterupgrade.ErrTargetChanged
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
	case http.StatusBadGateway, http.StatusInternalServerError, http.StatusServiceUnavailable,
		http.StatusGatewayTimeout, http.StatusTooManyRequests:
		return apierrors.NewGenericServerResponse(status, "POST", schema.GroupResource{}, "",
			"node image broker temporarily unavailable", 0, false)
	}
	return fmt.Errorf("node image broker returned HTTP %d", status)
}
