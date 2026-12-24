package workflow

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// answered is what a request came to as its client reads it: the result with its status, or the refusal or the
// management API's error with theirs.
func answered(t *testing.T, status int, result any, err error) (int, map[string]any) {
	t.Helper()
	if err != nil {
		body := map[string]any{"message": err.Error()}
		if refused, ok := errors.AsType[*refuse.Refusal](err); ok {
			body["reason"] = refused.AnswerReason
			return refused.Status, body
		}
		return failedStatus(err), body
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	_ = json.Unmarshal(data, &body)
	return status, body
}

func failedStatus(err error) int {
	switch {
	case apierrors.IsNotFound(err):
		return http.StatusNotFound
	case apierrors.IsConflict(err), apierrors.IsAlreadyExists(err):
		return http.StatusConflict
	}
	return http.StatusBadGateway
}

// clearAnswered is answered for a clear, whose steps are told also when it stopped.
func clearAnswered(t *testing.T, cleared Cleared, err error) (int, map[string]any) {
	t.Helper()
	status := http.StatusOK
	if cleared.Stopped != nil {
		status = failedStatus(cleared.Stopped)
	}
	return answered(t, status, map[string]any{"steps": cleared.Steps}, err)
}

// decodeRequest reads the request's body, which may be empty.
func decodeRequest(t *testing.T, body string, into any) {
	t.Helper()
	if err := json.Unmarshal([]byte(cmp.Or(body, "{}")), into); err != nil {
		t.Fatal(err)
	}
}

type fakeStationBootstrap struct{ paths []string }

func (f *fakeStationBootstrap) Address() string { return "10.11.14.128:18443" }

func (f *fakeStationBootstrap) TunnelAddress() string { return "10.254.240.1:18443" }

func (f *fakeStationBootstrap) Digest(_ context.Context, path string) (string, error) {
	f.paths = append(f.paths, path)
	if path == "/v1/bootstrap/ca" {
		return "cadigest", nil
	}
	return "uplinkdigest", nil
}

func (f *fakeStationBootstrap) Open(_ context.Context, path string) (io.ReadCloser, int64, error) {
	f.paths = append(f.paths, path)
	return io.NopCloser(strings.NewReader(fakeInstaller)), int64(len(fakeInstaller)), nil
}

func (f *fakeStationBootstrap) BundleDigest(context.Context) (string, error) {
	return sha256Hex(fakeInstaller), nil
}

// fakeInstaller is what the fake Station API serves as the installer.
const fakeInstaller = "installer bytes"

// testProvisionRun is the run of p, logged in to machine, if any.
func testProvisionRun(g *Service, machine provisioning.Machine, p *rlarkv1alpha1.ClusterProvision) *provisionRun {
	run := g.newProvisionRun(p.Name, "")
	run.machine, run.p = machine, p
	return run
}

// newJoinStatus is the status of a join that has not started, on a machine that showed hostKey.
func newJoinStatus(hostKey string) rlarkv1alpha1.NodeJoinStatus {
	status := rlarkv1alpha1.NodeJoinStatus{StagedRunStatus: newStagedRunStatus(joinStages)}
	status.HostKey = hostKey
	return status
}
