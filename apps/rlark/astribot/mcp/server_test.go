package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/yaml"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

type fakeGateway struct {
	nodes         []rlarkv1alpha1.Node
	jobs          map[string]*rlarkv1alpha1.Job
	listErr       error
	getNodeErr    error
	createErr     error
	getJobErr     error
	suspendErr    error
	suspendCalled int
	lastToken     string
}

func (f *fakeGateway) ListNodes(ctx context.Context, namespace string) ([]rlarkv1alpha1.Node, error) {
	f.lastToken = BearerTokenFromContext(ctx)
	if f.listErr != nil {
		return nil, f.listErr
	}
	if namespace == "" {
		return f.nodes, nil
	}
	var out []rlarkv1alpha1.Node
	for _, n := range f.nodes {
		if n.Namespace == namespace {
			out = append(out, n)
		}
	}
	return out, nil
}

func (f *fakeGateway) GetNode(ctx context.Context, namespace, name string) (*rlarkv1alpha1.Node, error) {
	f.lastToken = BearerTokenFromContext(ctx)
	if f.getNodeErr != nil {
		return nil, f.getNodeErr
	}
	for i := range f.nodes {
		if f.nodes[i].Namespace == namespace && f.nodes[i].Name == name {
			return &f.nodes[i], nil
		}
	}
	return nil, &GatewayError{StatusCode: http.StatusNotFound, Method: "GET", Path: nodesAPIPath, Message: "node not found"}
}

func (f *fakeGateway) CreateJob(ctx context.Context, job *rlarkv1alpha1.Job) (*rlarkv1alpha1.Job, error) {
	f.lastToken = BearerTokenFromContext(ctx)
	if f.createErr != nil {
		return nil, f.createErr
	}
	cp := job.DeepCopy()
	cp.Status.Phase = rlarkv1alpha1.JobPhasePending
	cp.Generation = 1
	f.jobs[cp.Name] = cp
	return cp, nil
}

func (f *fakeGateway) GetJob(ctx context.Context, name string) (*rlarkv1alpha1.Job, error) {
	f.lastToken = BearerTokenFromContext(ctx)
	if f.getJobErr != nil {
		return nil, f.getJobErr
	}
	job, ok := f.jobs[name]
	if !ok {
		return nil, &GatewayError{StatusCode: http.StatusNotFound, Method: "GET", Path: jobsAPIPath + "/" + name, Message: "not found"}
	}
	return job.DeepCopy(), nil
}

func (f *fakeGateway) SuspendJob(ctx context.Context, name string) (*rlarkv1alpha1.Job, error) {
	f.lastToken = BearerTokenFromContext(ctx)
	f.suspendCalled++
	if f.suspendErr != nil {
		return nil, f.suspendErr
	}
	job, ok := f.jobs[name]
	if !ok {
		return nil, &GatewayError{StatusCode: http.StatusNotFound, Method: "PATCH", Path: jobsAPIPath + "/" + name, Message: "not found"}
	}
	job.Spec.Suspended = true
	job.Status.Phase = rlarkv1alpha1.JobPhaseStopped
	job.Status.ObservedGeneration = job.Generation
	return job.DeepCopy(), nil
}

type fakeAssets struct {
	entries []AssetEntry
	err     error
}

func (f *fakeAssets) ListAssets(_ context.Context, robotType, sdkVersion string) ([]AssetEntry, error) {
	if f.err != nil {
		return nil, f.err
	}
	var out []AssetEntry
	for _, e := range f.entries {
		if (robotType == "" || e.RobotType == robotType) && (sdkVersion == "" || e.SDKVersion == sdkVersion) {
			out = append(out, e)
		}
	}
	return out, nil
}

func fixtureGateway() *fakeGateway {
	readyTrue := true
	return &fakeGateway{
		nodes: []rlarkv1alpha1.Node{
			{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "s1u-01",
					Namespace: "robots",
					Labels: map[string]string{
						RobotModelLabel:      "s1u",
						RobotPlaceLabel:      "2-3",
						RobotHolderLabel:     "rlark",
						RobotPowerStateLabel: "on",
						CalibratedLabel:      "2026-12-30",
						RobotClaimLabel:      "run-42",
					},
					Annotations: map[string]string{
						CalibrationAnnotation: `{"id":"cal-99","date":"2026-12-30"}`,
					},
				},
				Spec: rlarkv1alpha1.NodeSpec{DisplayName: "Bench-01"},
			},
			{
				ObjectMeta: metav1.ObjectMeta{Name: "gpu-01", Namespace: "compute"},
				Spec:       rlarkv1alpha1.NodeSpec{Unschedulable: false},
				Status: rlarkv1alpha1.NodeStatus{
					Phase:           rlarkv1alpha1.NodeOnline,
					KubernetesReady: &readyTrue,
					Capacity: corev1.ResourceList{
						corev1.ResourceCPU:                    resource.MustParse("32"),
						corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("8"),
					},
					Allocatable: corev1.ResourceList{
						corev1.ResourceCPU:                    resource.MustParse("30"),
						corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("8"),
					},
				},
			},
			{
				ObjectMeta: metav1.ObjectMeta{Name: "cpu-01", Namespace: "compute"},
				Spec:       rlarkv1alpha1.NodeSpec{Unschedulable: true},
				Status: rlarkv1alpha1.NodeStatus{
					Phase: rlarkv1alpha1.NodeCordoned,
					Conditions: []metav1.Condition{
						{Type: "Ready", Status: metav1.ConditionTrue},
					},
					Capacity: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("16")},
				},
			},
		},
		jobs: map[string]*rlarkv1alpha1.Job{
			"other-training-job": {
				ObjectMeta: metav1.ObjectMeta{
					Name:   "other-training-job",
					Labels: map[string]string{"rlark.io/workload": "training"},
				},
				Status: rlarkv1alpha1.JobStatus{Phase: rlarkv1alpha1.JobPhaseRunning},
			},
			"unlabeled-job": {
				ObjectMeta: metav1.ObjectMeta{Name: "unlabeled-job"},
				Status:     rlarkv1alpha1.JobStatus{Phase: rlarkv1alpha1.JobPhaseRunning},
			},
		},
	}
}

func TestNewServerRejectsNilDeps(t *testing.T) {
	if _, err := NewServer(nil, &fakeAssets{}); err == nil {
		t.Fatal("expected error for nil gateway")
	}
	if _, err := NewServer(fixtureGateway(), nil); err == nil {
		t.Fatal("expected error for nil assets")
	}
}

func TestStdioLifecycleAndAllSixTools(t *testing.T) {
	gw := fixtureGateway()
	assets := &fakeAssets{entries: []AssetEntry{
		{RobotType: "s1u", SDKVersion: "v1", KPFSPath: DefaultRobotAssetsRoot + "/s1u/v1"},
	}}
	srv, err := NewServer(gw, assets)
	if err != nil {
		t.Fatal(err)
	}

	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"astriguard_list_robots","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"astriguard_list_compute","arguments":{"gpu_only":true}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"astriguard_list_robot_assets","arguments":{"robot_type":"s1u"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"astriguard_submit_agentsim_job","arguments":{"mode":"interactive","robot_type":"s1u","sdk_version":"v1","session_id":"sess-1","robot_name":"s1u-01","cluster_id":"cluster-a"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"astriguard_get_agentsim_job","arguments":{"name":"agentsim-sess-1"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"astriguard_stop_agentsim_job","arguments":{"name":"agentsim-sess-1"}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"astriguard_stop_agentsim_job","arguments":{"name":"other-training-job"}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"astriguard_stop_agentsim_job","arguments":{"name":"unlabeled-job"}}}`,
		`{not-json`,
		`{"jsonrpc":"2.0","id":11,"method":"unknown/method"}`,
	}, "\n")

	var out bytes.Buffer
	if err := srv.ServeStdio(t.Context(), strings.NewReader(in), &out); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	// 12 responses (notification produces none).
	if len(lines) != 12 {
		t.Fatalf("expected 12 responses, got %d:\n%s", len(lines), out.String())
	}

	decodeResult := func(idx int) (rpcResponse, map[string]any) {
		var resp rpcResponse
		if err := json.Unmarshal([]byte(lines[idx]), &resp); err != nil {
			t.Fatalf("line %d unmarshal: %v", idx, err)
		}
		if resp.Error != nil {
			return resp, nil
		}
		resMap, _ := resp.Result.(map[string]any)
		return resp, resMap
	}
	decodeToolJSON := func(idx int) (bool, map[string]any, string) {
		resp, res := decodeResult(idx)
		if resp.Error != nil {
			t.Fatalf("line %d unexpected rpc error: %+v", idx, resp.Error)
		}
		isErr, _ := res["isError"].(bool)
		content := res["content"].([]any)
		text := content[0].(map[string]any)["text"].(string)
		if isErr {
			return true, nil, text
		}
		var body map[string]any
		if err := json.Unmarshal([]byte(text), &body); err != nil {
			t.Fatalf("line %d tool JSON parse: %v (%s)", idx, err, text)
		}
		return false, body, text
	}

	// initialize
	_, initRes := decodeResult(0)
	if initRes["protocolVersion"] != ProtocolVersion {
		t.Errorf("unexpected protocolVersion: %v", initRes["protocolVersion"])
	}
	// tools/list
	_, listRes := decodeResult(1)
	if len(listRes["tools"].([]any)) != 6 {
		t.Errorf("expected 6 tools, got %d", len(listRes["tools"].([]any)))
	}
	// list_robots
	if isErr, body, text := decodeToolJSON(2); isErr || body["count"] != float64(1) {
		t.Fatalf("list_robots failed: err=%v body=%v text=%s", isErr, body, text)
	}
	// list_compute (gpu_only=true filters out cpu-01 and robot s1u-01)
	if isErr, body, text := decodeToolJSON(3); isErr || body["count"] != float64(1) {
		t.Fatalf("list_compute failed: err=%v body=%v text=%s", isErr, body, text)
	}
	// list_robot_assets
	if isErr, body, text := decodeToolJSON(4); isErr || body["count"] != float64(1) {
		t.Fatalf("list_robot_assets failed: err=%v body=%v text=%s", isErr, body, text)
	}
	// submit_agentsim_job (interactive + calibration injected)
	if isErr, body, text := decodeToolJSON(5); isErr || body["name"] != "agentsim-sess-1" || body["ownership_verified"] != true {
		t.Fatalf("submit_agentsim_job failed: err=%v body=%v text=%s", isErr, body, text)
	}
	created := gw.jobs["agentsim-sess-1"]
	if created == nil || created.Labels[WorkloadLabelKey] != WorkloadLabelAgentSim {
		t.Fatalf("created job missing ownership label: %+v", created)
	}
	if created.Annotations[CalibratedLabel] != "2026-12-30" || !strings.Contains(created.Annotations[CalibrationAnnotation], "cal-99") {
		t.Fatalf("calibration annotations missing: %+v", created.Annotations)
	}
	c := created.Spec.Tasks[0].Workload.Template.Spec.Containers[0]
	if c.Image != DefaultAgentSimImage {
		t.Errorf("unexpected image: %s", c.Image)
	}
	mountPaths := map[string]string{}
	for _, m := range c.VolumeMounts {
		mountPaths[m.MountPath] = m.SubPath
	}
	for path, wantSub := range map[string]string{
		"/robot":        "post_train/agent_sim/robots/s1u/v1",
		"/assets":       "post_train/agent_sim/assets",
		"/cache":        "post_train/agent_sim/cache",
		"/workspace":    "post_train/agent_sim/workspaces/sess-1",
		"/fleet/runner": "post_train/fleet/runner",
	} {
		if mountPaths[path] != wantSub {
			t.Errorf("mount %s subpath=%q want %q", path, mountPaths[path], wantSub)
		}
	}

	// get_agentsim_job
	if isErr, body, text := decodeToolJSON(6); isErr || body["ownershipVerified"] != true || body["phase"] != "Pending" {
		t.Fatalf("get_agentsim_job failed: err=%v body=%v text=%s", isErr, body, text)
	}
	// stop_agentsim_job succeeds on owned job
	if isErr, body, text := decodeToolJSON(7); isErr || body["suspended"] != true || gw.suspendCalled != 1 {
		t.Fatalf("stop_agentsim_job failed: err=%v body=%v text=%s called=%d", isErr, body, text, gw.suspendCalled)
	}
	// stop_agentsim_job strictly refuses wrong label without calling SuspendJob
	if isErr, _, text := decodeToolJSON(8); !isErr || !strings.Contains(text, WorkloadLabelKey+"="+WorkloadLabelAgentSim) || gw.suspendCalled != 1 {
		t.Fatalf("expected refusal for wrong label: err=%v text=%s called=%d", isErr, text, gw.suspendCalled)
	}
	// stop_agentsim_job strictly refuses missing label without calling SuspendJob
	if isErr, _, text := decodeToolJSON(9); !isErr || !strings.Contains(text, WorkloadLabelKey+"="+WorkloadLabelAgentSim) || gw.suspendCalled != 1 {
		t.Fatalf("expected refusal for missing label: err=%v text=%s called=%d", isErr, text, gw.suspendCalled)
	}
	// invalid JSON
	if resp, _ := decodeResult(10); resp.Error == nil || resp.Error.Code != jsonRPCParseError {
		t.Errorf("expected parse error, got %+v", resp.Error)
	}
	// unknown method
	if resp, _ := decodeResult(11); resp.Error == nil || resp.Error.Code != jsonRPCMethodNotFound {
		t.Errorf("expected method not found, got %+v", resp.Error)
	}
}

func TestHTTPTransportSSEAndBearerForwarding(t *testing.T) {
	gw := fixtureGateway()
	srv, err := NewServer(gw, &fakeAssets{})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.HTTPHandler())
	defer ts.Close()

	// Health check
	hResp, err := http.Get(ts.URL + "/healthz")
	if err != nil || hResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz failed: resp=%v err=%v", hResp, err)
	}
	_ = hResp.Body.Close()

	// Streamable HTTP POST /mcp with Bearer token forwarding
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"astriguard_list_robots","arguments":{}}}`))
	req.Header.Set("Authorization", "Bearer user-bearer-xyz")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected SSE response: status=%d ct=%s body=%s", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
	if !strings.HasPrefix(string(body), "event: message\ndata: ") {
		t.Fatalf("missing SSE framing: %s", body)
	}
	if gw.lastToken != "user-bearer-xyz" {
		t.Errorf("bearer token not forwarded: got %q", gw.lastToken)
	}

	// Notification returns 202
	nResp, err := http.Post(ts.URL+"/mcp", "application/json", strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	if err != nil || nResp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 for notification, got %v err=%v", nResp, err)
	}
	_ = nResp.Body.Close()

	// GET /mcp emits SSE endpoint event
	sseCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, ts.URL+"/mcp", nil)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 64)
	n, _ := sseResp.Body.Read(buf)
	cancel()
	_ = sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK || !strings.Contains(string(buf[:n]), "event: endpoint\ndata: /mcp") {
		t.Fatalf("unexpected GET /mcp SSE output: status=%d data=%q", sseResp.StatusCode, string(buf[:n]))
	}
}

func TestSubmitValidationDryRunAndErrors(t *testing.T) {
	gw := fixtureGateway()
	// Add duplicate robot name across namespaces to test ambiguous resolution rejection.
	gw.nodes = append(gw.nodes, rlarkv1alpha1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: "s1u-01", Namespace: "robots-b", Labels: map[string]string{RobotModelLabel: "s1u"}},
	})
	srv, err := NewServer(gw, &fakeAssets{})
	if err != nil {
		t.Fatal(err)
	}

	// Dry run with episode_pool + multi-GPU + explicit robot_namespace does not create a Job.
	res, err := srv.callTool(t.Context(), "astriguard_submit_agentsim_job", json.RawMessage(`{
		"mode":"episode_pool","robot_type":"s1u","sdk_version":"v1","session_id":"pool-1",
		"gpus":4,"replicas":2,"robot_name":"s1u-01","robot_namespace":"robots","dry_run":true
	}`))
	if err != nil || res.IsError {
		t.Fatalf("dry_run failed: res=%+v err=%v", res, err)
	}
	if _, exists := gw.jobs["agentsim-pool-1"]; exists {
		t.Fatal("dry_run must not call CreateJob")
	}

	// Ambiguous robot_name without robot_namespace fails.
	if _, err := srv.callTool(t.Context(), "astriguard_submit_agentsim_job", json.RawMessage(`{
		"mode":"interactive","robot_type":"s1u","sdk_version":"v1","session_id":"ambig","robot_name":"s1u-01"
	}`)); err == nil || !strings.Contains(err.Error(), "robot_namespace") {
		t.Fatalf("expected ambiguous robot error, got %v", err)
	}

	// Invalid inputs rejected.
	for name, payload := range map[string]string{
		"bad mode":        `{"mode":"bogus","robot_type":"s1u","sdk_version":"v1","session_id":"s1"}`,
		"interactive 2g":  `{"mode":"interactive","robot_type":"s1u","sdk_version":"v1","session_id":"s1","gpus":2}`,
		"traversal robot": `{"mode":"interactive","robot_type":"../etc","sdk_version":"v1","session_id":"s1"}`,
		"bad session":     `{"mode":"interactive","robot_type":"s1u","sdk_version":"v1","session_id":"BAD_SESSION"}`,
		"unknown field":   `{"mode":"interactive","robot_type":"s1u","sdk_version":"v1","session_id":"s1","bogus":1}`,
	} {
		if _, err := srv.callTool(t.Context(), "astriguard_submit_agentsim_job", json.RawMessage(payload)); err == nil {
			t.Errorf("%s: expected validation error", name)
		}
	}

	// Gateway error propagation on list and stop.
	gw.listErr = errors.New("gateway down")
	if _, err := srv.callTool(t.Context(), "astriguard_list_robots", nil); !errors.Is(err, gw.listErr) {
		t.Errorf("expected gateway listErr propagation, got %v", err)
	}
	gw.listErr = nil
	gw.getJobErr = errors.New("lookup failed")
	if _, err := srv.callTool(t.Context(), "astriguard_stop_agentsim_job", json.RawMessage(`{"name":"agentsim-s1"}`)); !errors.Is(err, gw.getJobErr) {
		t.Errorf("expected gateway getJobErr propagation, got %v", err)
	}
}

func TestCanonicalDeployTemplatesValid(t *testing.T) {
	path := filepath.Join("..", "..", "..", "..", "astribot", "deploy", "agentsim-job.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	docs := strings.Split(string(raw), "\n---")
	var jobs []*rlarkv1alpha1.Job
	for _, doc := range docs {
		if strings.TrimSpace(doc) == "" || !strings.Contains(doc, "kind: Job") {
			continue
		}
		var job rlarkv1alpha1.Job
		if err := yaml.Unmarshal([]byte(doc), &job); err != nil {
			t.Fatalf("unmarshal template: %v", err)
		}
		jobs = append(jobs, &job)
	}
	if len(jobs) != 2 {
		t.Fatalf("expected 2 Job templates, got %d", len(jobs))
	}
	for _, job := range jobs {
		if !isAgentSimJob(job) {
			t.Errorf("template %s missing ownership label %s=%s", job.Name, WorkloadLabelKey, WorkloadLabelAgentSim)
		}
		c := job.Spec.Tasks[0].Workload.Template.Spec.Containers[0]
		if c.Image != DefaultAgentSimImage {
			t.Errorf("template %s image=%q want %q", job.Name, c.Image, DefaultAgentSimImage)
		}
		if len(c.VolumeMounts) != 5 {
			t.Errorf("template %s expected 5 volumeMounts, got %d", job.Name, len(c.VolumeMounts))
		}
		for _, vm := range c.VolumeMounts {
			if !strings.HasPrefix(vm.SubPath, "post_train/") {
				t.Errorf("template %s mount %s unexpected subPath %q", job.Name, vm.MountPath, vm.SubPath)
			}
		}
	}
}
