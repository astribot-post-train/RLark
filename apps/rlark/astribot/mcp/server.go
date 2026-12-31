package mcp

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

const (
	ProtocolVersion = "2025-03-26"
	ServerName      = "astriguard-mcp"
	ServerVersion   = "0.1.0"

	maxMessageBytes = 4 << 20

	jsonRPCParseError     = -32700
	jsonRPCInvalidRequest = -32600
	jsonRPCMethodNotFound = -32601
	jsonRPCInvalidParams  = -32602
)

// Server exposes RLark AstriGuard operations as a dual-transport MCP server.
type Server struct {
	gateway GatewayClient
	assets  AssetIndex
}

// NewServer constructs a Server from small injected dependencies without side effects.
func NewServer(gateway GatewayClient, assets AssetIndex) (*Server, error) {
	if gateway == nil {
		return nil, errors.New("gateway client is required")
	}
	if assets == nil {
		return nil, errors.New("asset index is required")
	}
	return &Server{gateway: gateway, assets: assets}, nil
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

type toolCallResult struct {
	Content []toolContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

type toolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// ToolDefinitions returns the MCP tool definitions served by this server.
func (s *Server) ToolDefinitions() []toolDefinition {
	return []toolDefinition{
		{
			Name:        "astriguard_list_robots",
			Description: "List RLark robot nodes with display name, place, model, holder, power state, calibration status, claim, and namespace.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"namespace": map[string]any{"type": "string", "description": "Optional namespace filter."},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        "astriguard_get_robot_calibration",
			Description: "Read a robot node's active camera calibration metadata (rlark.io/robot-model, rlark.io/calibrated, and parsed rlark.io/robot-calibration).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"name"},
				"properties": map[string]any{
					"name":      map[string]any{"type": "string", "description": "RLark robot node name (e.g. s1u-034)."},
					"namespace": map[string]any{"type": "string", "description": "Optional namespace. When omitted, looks up the node via ListNodes."},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        "astriguard_list_compute",
			Description: "List non-robot GPU and compute nodes with capacity, allocatable resources, unschedulable flag, readiness, and phase.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"namespace": map[string]any{"type": "string", "description": "Optional namespace filter."},
					"gpu_only":  map[string]any{"type": "boolean", "description": "Only return nodes advertising nvidia.com/gpu capacity."},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        "astriguard_list_robot_assets",
			Description: "Scan ASTRIGUARD_ROBOT_ASSETS_ROOT for robot_type/sdk_version asset packs and optional default_spec metadata.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"robot_type":  map[string]any{"type": "string", "description": "Optional robot type filter."},
					"sdk_version": map[string]any{"type": "string", "description": "Optional SDK version filter."},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        "astriguard_submit_agentsim_job",
			Description: "Validate and submit an AgentSim Job (interactive or episode_pool) with rlark.io/workload=agentsim ownership label, KPFS subpaths, and optional robot calibration injection.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"mode", "robot_type", "sdk_version", "session_id"},
				"properties": map[string]any{
					"mode":            map[string]any{"type": "string", "enum": []string{ModeInteractive, ModeEpisodePool}},
					"robot_type":      map[string]any{"type": "string"},
					"sdk_version":     map[string]any{"type": "string"},
					"session_id":      map[string]any{"type": "string"},
					"gpus":            map[string]any{"type": "integer", "minimum": 1, "maximum": maxGPUs},
					"replicas":        map[string]any{"type": "integer", "minimum": 1, "maximum": maxReplicas},
					"image":           map[string]any{"type": "string", "default": DefaultAgentSimImage},
					"job_name":        map[string]any{"type": "string"},
					"domain":          map[string]any{"type": "string", "default": DefaultAgentSimDomain},
					"cluster_id":      map[string]any{"type": "string"},
					"robot_name":      map[string]any{"type": "string"},
					"robot_namespace": map[string]any{"type": "string"},
					"dry_run":         map[string]any{"type": "boolean"},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        "astriguard_get_agentsim_job",
			Description: "Read a Job and report its phase, observedGeneration, AgentSim ownership label check, and service endpoints.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"name"},
				"properties": map[string]any{
					"name": map[string]any{"type": "string", "description": "RLark Job name."},
				},
				"additionalProperties": false,
			},
		},
		{
			Name:        "astriguard_stop_agentsim_job",
			Description: "Suspend an AgentSim Job after verifying metadata.labels[\"rlark.io/workload\"] == \"agentsim\". Strictly refuses non-AgentSim Jobs.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"name"},
				"properties": map[string]any{
					"name": map[string]any{"type": "string", "description": "RLark Job name."},
				},
				"additionalProperties": false,
			},
		},
	}
}

// HandleJSONRPC processes a single JSON-RPC 2.0 request. It returns nil when
// the input is a notification (no response should be written).
func (s *Server) HandleJSONRPC(ctx context.Context, raw []byte) *rpcResponse {
	var req rpcRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &rpcError{Code: jsonRPCParseError, Message: fmt.Sprintf("parse error: %v", err)},
		}
	}
	if req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" {
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      responseID(req.ID),
			Error:   &rpcError{Code: jsonRPCInvalidRequest, Message: "invalid JSON-RPC 2.0 request"},
		}
	}

	isNotification := len(bytes.TrimSpace(req.ID)) == 0
	if req.Method == "notifications/initialized" {
		if isNotification {
			return nil
		}
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	}

	var resp *rpcResponse
	switch req.Method {
	case "initialize":
		resp = &rpcResponse{
			JSONRPC: "2.0",
			ID:      responseID(req.ID),
			Result: map[string]any{
				"protocolVersion": ProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": ServerName, "version": ServerVersion},
			},
		}
	case "ping":
		resp = &rpcResponse{JSONRPC: "2.0", ID: responseID(req.ID), Result: map[string]any{}}
	case "tools/list":
		resp = &rpcResponse{
			JSONRPC: "2.0",
			ID:      responseID(req.ID),
			Result:  map[string]any{"tools": s.ToolDefinitions()},
		}
	case "tools/call":
		var params toolCallParams
		if err := decodeArgs(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
			resp = &rpcResponse{
				JSONRPC: "2.0",
				ID:      responseID(req.ID),
				Error:   &rpcError{Code: jsonRPCInvalidParams, Message: "invalid tools/call params"},
			}
			break
		}
		result, err := s.callTool(ctx, params.Name, params.Arguments)
		if err != nil {
			result = errorToolResult(err)
		}
		resp = &rpcResponse{JSONRPC: "2.0", ID: responseID(req.ID), Result: result}
	default:
		resp = &rpcResponse{
			JSONRPC: "2.0",
			ID:      responseID(req.ID),
			Error:   &rpcError{Code: jsonRPCMethodNotFound, Message: fmt.Sprintf("method %q not found", req.Method)},
		}
	}
	if isNotification {
		return nil
	}
	return resp
}

func (s *Server) callTool(ctx context.Context, name string, rawArgs json.RawMessage) (toolCallResult, error) {
	switch name {
	case "astriguard_list_robots":
		return s.toolListRobots(ctx, rawArgs)
	case "astriguard_get_robot_calibration":
		return s.toolGetRobotCalibration(ctx, rawArgs)
	case "astriguard_list_compute":
		return s.toolListCompute(ctx, rawArgs)
	case "astriguard_list_robot_assets":
		return s.toolListRobotAssets(ctx, rawArgs)
	case "astriguard_submit_agentsim_job":
		return s.toolSubmitAgentSimJob(ctx, rawArgs)
	case "astriguard_get_agentsim_job":
		return s.toolGetAgentSimJob(ctx, rawArgs)
	case "astriguard_stop_agentsim_job":
		return s.toolStopAgentSimJob(ctx, rawArgs)
	default:
		return toolCallResult{}, fmt.Errorf("unknown tool %q", name)
	}
}

func (s *Server) toolListRobots(ctx context.Context, rawArgs json.RawMessage) (toolCallResult, error) {
	var args struct {
		Namespace string `json:"namespace,omitempty"`
	}
	if err := decodeArgs(rawArgs, &args); err != nil {
		return toolCallResult{}, err
	}
	nodes, err := s.gateway.ListNodes(ctx, args.Namespace)
	if err != nil {
		return toolCallResult{}, err
	}
	type robotView struct {
		Name        string `json:"name"`
		DisplayName string `json:"displayName,omitempty"`
		Place       string `json:"place,omitempty"`
		Model       string `json:"model"`
		Holder      string `json:"holder,omitempty"`
		Power       string `json:"power,omitempty"`
		Calibrated  string `json:"calibrated,omitempty"`
		Claim       string `json:"claim,omitempty"`
		Namespace   string `json:"namespace"`
	}
	robots := []robotView{}
	for _, n := range nodes {
		model := n.Labels[RobotModelLabel]
		if model == "" {
			continue
		}
		robots = append(robots, robotView{
			Name:        n.Name,
			DisplayName: n.Spec.DisplayName,
			Place:       cmp.Or(n.Labels[RobotPlaceLabel], n.Labels[RobotPlaceSetLabel]),
			Model:       model,
			Holder:      n.Labels[RobotHolderLabel],
			Power:       n.Labels[RobotPowerStateLabel],
			Calibrated:  n.Labels[CalibratedLabel],
			Claim:       n.Labels[RobotClaimLabel],
			Namespace:   n.Namespace,
		})
	}
	return jsonToolResult(map[string]any{"robots": robots, "count": len(robots)})
}

func (s *Server) toolGetRobotCalibration(ctx context.Context, rawArgs json.RawMessage) (toolCallResult, error) {
	var args struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace,omitempty"`
	}
	if err := decodeArgs(rawArgs, &args); err != nil {
		return toolCallResult{}, err
	}
	name := strings.TrimSpace(args.Name)
	if err := validatePathToken("robot name", name); err != nil {
		return toolCallResult{}, err
	}
	namespace := strings.TrimSpace(args.Namespace)
	if namespace != "" {
		if err := validatePathToken("namespace", namespace); err != nil {
			return toolCallResult{}, err
		}
	} else {
		matched, err := s.resolveRobotNode(ctx, "", name)
		if err != nil {
			return toolCallResult{}, err
		}
		namespace = matched.Namespace
	}
	node, err := s.gateway.GetNode(ctx, namespace, name)
	if err != nil {
		return toolCallResult{}, err
	}

	resolvedName := cmp.Or(node.Name, name)
	resolvedNS := cmp.Or(node.Namespace, namespace)
	calibratedDate := node.Labels[CalibratedLabel]
	cameras := map[string]any{}
	var rawCalibration map[string]any
	if rawText := strings.TrimSpace(node.Annotations[CalibrationAnnotation]); rawText != "" {
		if err := json.Unmarshal([]byte(rawText), &rawCalibration); err != nil {
			return toolCallResult{}, fmt.Errorf("parse %s annotation on %s/%s: %w", CalibrationAnnotation, resolvedNS, resolvedName, err)
		}
		if cams, ok := rawCalibration["cameras"].(map[string]any); ok {
			cameras = cams
		}
	}

	return jsonToolResult(map[string]any{
		"name":            resolvedName,
		"namespace":       resolvedNS,
		"robot_type":      node.Labels[RobotModelLabel],
		"calibrated":      calibratedDate != "" && rawCalibration != nil,
		"calibrated_date": calibratedDate,
		"cameras":         cameras,
		"raw_calibration": rawCalibration,
	})
}

func (s *Server) toolListCompute(ctx context.Context, rawArgs json.RawMessage) (toolCallResult, error) {
	var args struct {
		Namespace string `json:"namespace,omitempty"`
		GPUOnly   bool   `json:"gpu_only,omitempty"`
	}
	if err := decodeArgs(rawArgs, &args); err != nil {
		return toolCallResult{}, err
	}
	nodes, err := s.gateway.ListNodes(ctx, args.Namespace)
	if err != nil {
		return toolCallResult{}, err
	}
	type computeView struct {
		Name          string            `json:"name"`
		Namespace     string            `json:"namespace"`
		Capacity      map[string]string `json:"capacity,omitempty"`
		Allocatable   map[string]string `json:"allocatable,omitempty"`
		Unschedulable bool              `json:"unschedulable"`
		Ready         *bool             `json:"ready,omitempty"`
		Phase         string            `json:"phase,omitempty"`
	}
	compute := []computeView{}
	for _, n := range nodes {
		if n.Labels[RobotModelLabel] != "" {
			continue
		}
		if args.GPUOnly {
			qty, ok := n.Status.Capacity[corev1.ResourceName("nvidia.com/gpu")]
			if !ok || qty.IsZero() {
				continue
			}
		}
		compute = append(compute, computeView{
			Name:          n.Name,
			Namespace:     n.Namespace,
			Capacity:      resourceListStrings(n.Status.Capacity),
			Allocatable:   resourceListStrings(n.Status.Allocatable),
			Unschedulable: n.Spec.Unschedulable,
			Ready:         nodeReady(&n),
			Phase:         string(n.Status.Phase),
		})
	}
	return jsonToolResult(map[string]any{"nodes": compute, "count": len(compute)})
}

func (s *Server) toolListRobotAssets(ctx context.Context, rawArgs json.RawMessage) (toolCallResult, error) {
	var args struct {
		RobotType  string `json:"robot_type,omitempty"`
		SDKVersion string `json:"sdk_version,omitempty"`
	}
	if err := decodeArgs(rawArgs, &args); err != nil {
		return toolCallResult{}, err
	}
	entries, err := s.assets.ListAssets(ctx, args.RobotType, args.SDKVersion)
	if err != nil {
		return toolCallResult{}, err
	}
	return jsonToolResult(map[string]any{"assets": entries, "count": len(entries)})
}

func (s *Server) toolSubmitAgentSimJob(ctx context.Context, rawArgs json.RawMessage) (toolCallResult, error) {
	var req SubmitJobRequest
	if err := decodeArgs(rawArgs, &req); err != nil {
		return toolCallResult{}, err
	}
	req, err := normalizeAndValidateSubmit(req)
	if err != nil {
		return toolCallResult{}, err
	}

	var cal *CalibrationInfo
	if req.RobotName != "" {
		node, err := s.resolveRobotNode(ctx, req.RobotNamespace, req.RobotName)
		if err != nil {
			return toolCallResult{}, fmt.Errorf("resolve robot %q for calibration: %w", req.RobotName, err)
		}
		cal = extractCalibration(node)
	}

	job, err := BuildAgentSimJob(req, cal)
	if err != nil {
		return toolCallResult{}, err
	}
	if req.DryRun {
		return jsonToolResult(map[string]any{
			"dry_run":     true,
			"job":         job,
			"calibration": cal,
			"endpoints":   jobEndpoints(job),
		})
	}

	created, err := s.gateway.CreateJob(ctx, job)
	if err != nil {
		return toolCallResult{}, err
	}
	return jsonToolResult(map[string]any{
		"dry_run":            false,
		"name":               created.Name,
		"phase":              created.Status.Phase,
		"observedGeneration": created.Status.ObservedGeneration,
		"ownership_verified": isAgentSimJob(created),
		"calibration":        cal,
		"endpoints":          jobEndpoints(created),
		"job":                created,
	})
}

func (s *Server) toolGetAgentSimJob(ctx context.Context, rawArgs json.RawMessage) (toolCallResult, error) {
	var args struct {
		Name string `json:"name"`
	}
	if err := decodeArgs(rawArgs, &args); err != nil {
		return toolCallResult{}, err
	}
	name := strings.TrimSpace(args.Name)
	if err := validatePathToken("job name", name); err != nil {
		return toolCallResult{}, err
	}
	job, err := s.gateway.GetJob(ctx, name)
	if err != nil {
		return toolCallResult{}, err
	}
	return jsonToolResult(map[string]any{
		"name":               job.Name,
		"phase":              job.Status.Phase,
		"suspended":          job.Spec.Suspended,
		"generation":         job.Generation,
		"observedGeneration": job.Status.ObservedGeneration,
		"workloadLabel":      job.Labels[WorkloadLabelKey],
		"ownershipVerified":  isAgentSimJob(job),
		"endpoints":          jobEndpoints(job),
	})
}

func (s *Server) toolStopAgentSimJob(ctx context.Context, rawArgs json.RawMessage) (toolCallResult, error) {
	var args struct {
		Name string `json:"name"`
	}
	if err := decodeArgs(rawArgs, &args); err != nil {
		return toolCallResult{}, err
	}
	name := strings.TrimSpace(args.Name)
	if err := validatePathToken("job name", name); err != nil {
		return toolCallResult{}, err
	}
	job, err := s.gateway.GetJob(ctx, name)
	if err != nil {
		return toolCallResult{}, err
	}
	if !isAgentSimJob(job) {
		got := job.Labels[WorkloadLabelKey]
		return toolCallResult{}, fmt.Errorf(
			"refusing to stop job %q: missing required ownership label %s=%s (found %q)",
			name, WorkloadLabelKey, WorkloadLabelAgentSim, got,
		)
	}
	stopped, err := s.gateway.SuspendJob(ctx, name)
	if err != nil {
		return toolCallResult{}, err
	}
	return jsonToolResult(map[string]any{
		"name":               stopped.Name,
		"phase":              stopped.Status.Phase,
		"suspended":          stopped.Spec.Suspended,
		"observedGeneration": stopped.Status.ObservedGeneration,
		"ownershipVerified":  true,
	})
}

func (s *Server) resolveRobotNode(ctx context.Context, namespace, name string) (*rlarkv1alpha1.Node, error) {
	if namespace != "" {
		return s.gateway.GetNode(ctx, namespace, name)
	}
	nodes, err := s.gateway.ListNodes(ctx, "")
	if err != nil {
		return nil, err
	}
	var matches []rlarkv1alpha1.Node
	for _, n := range nodes {
		if n.Name == name {
			matches = append(matches, n)
		}
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("robot node %q not found", name)
	case 1:
		return &matches[0], nil
	default:
		return nil, fmt.Errorf("robot node %q matched %d namespaces; specify robot_namespace", name, len(matches))
	}
}

// ServeStdio runs a newline-delimited JSON-RPC 2.0 loop over in and out.
func (s *Server) ServeStdio(ctx context.Context, in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64<<10), maxMessageBytes)
	var mu sync.Mutex
	enc := json.NewEncoder(out)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		resp := s.HandleJSONRPC(ctx, line)
		if resp == nil {
			continue
		}
		mu.Lock()
		err := enc.Encode(resp)
		mu.Unlock()
		if err != nil {
			return fmt.Errorf("write stdio response: %w", err)
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read stdio input: %w", err)
	}
	return nil
}

// HTTPHandler returns an http.Handler supporting GET /healthz, Streamable HTTP
// POST /mcp (JSON or SSE response framing), and GET /mcp (SSE stream).
func (s *Server) HTTPHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"status":  "ok",
			"service": ServerName,
			"version": ServerVersion,
		})
	})
	mux.HandleFunc("POST /mcp", s.handleMCPPost)
	mux.HandleFunc("GET /mcp", s.handleMCPSSE)
	return mux
}

func (s *Server) handleMCPPost(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxMessageBytes+1))
	if err != nil {
		http.Error(w, "failed to read request body", http.StatusBadRequest)
		return
	}
	if len(body) > maxMessageBytes {
		http.Error(w, "request body exceeds maximum size", http.StatusRequestEntityTooLarge)
		return
	}
	ctx := r.Context()
	if token := extractBearerToken(r.Header.Get("Authorization")); token != "" {
		ctx = WithBearerToken(ctx, token)
	}
	resp := s.HandleJSONRPC(ctx, body)
	if resp == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	payload, err := json.Marshal(resp)
	if err != nil {
		http.Error(w, "failed to encode response", http.StatusInternalServerError)
		return
	}
	if wantsSSE(r.Header.Get("Accept")) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", payload)
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(payload)
}

func (s *Server) handleMCPSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "event: endpoint\ndata: /mcp\n\n")
	flusher.Flush()
	<-r.Context().Done()
}

func extractBearerToken(header string) string {
	const prefix = "Bearer "
	if len(header) > len(prefix) && strings.EqualFold(header[:len(prefix)], prefix) {
		return strings.TrimSpace(header[len(prefix):])
	}
	return ""
}

func wantsSSE(accept string) bool {
	return strings.Contains(accept, "text/event-stream") && !strings.Contains(accept, "application/json")
}

func decodeArgs(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		trimmed = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("invalid arguments: unexpected trailing data")
	}
	return nil
}

func jsonToolResult(value any) (toolCallResult, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return toolCallResult{}, fmt.Errorf("encode tool result: %w", err)
	}
	return toolCallResult{Content: []toolContent{{Type: "text", Text: string(data)}}}, nil
}

func errorToolResult(err error) toolCallResult {
	return toolCallResult{
		Content: []toolContent{{Type: "text", Text: err.Error()}},
		IsError: true,
	}
}

func responseID(id json.RawMessage) json.RawMessage {
	if len(bytes.TrimSpace(id)) == 0 {
		return json.RawMessage("null")
	}
	return id
}

func resourceListStrings(list corev1.ResourceList) map[string]string {
	if len(list) == 0 {
		return nil
	}
	out := make(map[string]string, len(list))
	for k, v := range list {
		out[string(k)] = v.String()
	}
	return out
}

func nodeReady(node *rlarkv1alpha1.Node) *bool {
	if node.Status.KubernetesReady != nil {
		v := *node.Status.KubernetesReady
		return &v
	}
	for _, cond := range node.Status.Conditions {
		if cond.Type == "Ready" {
			v := cond.Status == metav1.ConditionTrue
			return &v
		}
	}
	return nil
}
