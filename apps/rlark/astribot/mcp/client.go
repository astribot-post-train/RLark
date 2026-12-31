package mcp

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

const (
	// Gateway API paths match apps/rlark/pkg/gateway/router.go and rlarkctl/operations.go.
	nodesAPIPath = "/api/v1/rlinf.io/v1alpha1/nodes"
	jobsAPIPath  = "/api/v1/rlinf.io/v1alpha1/jobs"

	maxErrorBodyBytes  = 64 << 10
	defaultHTTPTimeout = 30 * time.Second
)

type bearerTokenKey struct{}

// WithBearerToken attaches a per-request Bearer token to ctx for downstream
// Gateway calls. An empty token leaves ctx unchanged.
func WithBearerToken(ctx context.Context, token string) context.Context {
	token = strings.TrimSpace(token)
	if token == "" {
		return ctx
	}
	return context.WithValue(ctx, bearerTokenKey{}, token)
}

// BearerTokenFromContext returns a per-request Bearer token stored on ctx, if any.
func BearerTokenFromContext(ctx context.Context) string {
	token, _ := ctx.Value(bearerTokenKey{}).(string)
	return token
}

// GatewayClient is the minimal RLark Gateway contract used by the MCP server.
type GatewayClient interface {
	ListNodes(ctx context.Context, namespace string) ([]rlarkv1alpha1.Node, error)
	GetNode(ctx context.Context, namespace, name string) (*rlarkv1alpha1.Node, error)
	CreateJob(ctx context.Context, job *rlarkv1alpha1.Job) (*rlarkv1alpha1.Job, error)
	GetJob(ctx context.Context, name string) (*rlarkv1alpha1.Job, error)
	SuspendJob(ctx context.Context, name string) (*rlarkv1alpha1.Job, error)
}

// GatewayError represents a non-2xx HTTP response returned by the RLark Gateway.
type GatewayError struct {
	StatusCode int
	Method     string
	Path       string
	Message    string
}

func (e *GatewayError) Error() string {
	return fmt.Sprintf("gateway %s %s returned HTTP %d: %s", e.Method, e.Path, e.StatusCode, e.Message)
}

// HTTPGatewayClient calls the RLark Gateway over HTTP using Bearer authentication.
type HTTPGatewayClient struct {
	baseURL string
	token   string
	http    *http.Client
}

// NewHTTPGatewayClient constructs an HTTPGatewayClient without performing I/O.
// If httpClient is nil, a default client with a 30s timeout that refuses redirects is used.
func NewHTTPGatewayClient(baseURL, token string, httpClient *http.Client) (*HTTPGatewayClient, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" || !slices.Contains([]string{"http", "https"}, parsed.Scheme) {
		return nil, fmt.Errorf("gateway URL %q must be an http or https URL with a host", baseURL)
	}
	if strings.ContainsAny(trimmed, "?#") {
		return nil, fmt.Errorf("gateway URL %q must not contain a query or fragment", baseURL)
	}
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout: defaultHTTPTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	return &HTTPGatewayClient{
		baseURL: trimmed,
		token:   strings.TrimSpace(token),
		http:    httpClient,
	}, nil
}

// ListNodes queries GET /api/v1/rlinf.io/v1alpha1/nodes with an optional namespace filter.
func (c *HTTPGatewayClient) ListNodes(ctx context.Context, namespace string) ([]rlarkv1alpha1.Node, error) {
	path := nodesAPIPath
	if ns := strings.TrimSpace(namespace); ns != "" {
		if err := validatePathToken("namespace", ns); err != nil {
			return nil, err
		}
		path += "?namespace=" + url.QueryEscape(ns)
	}
	var list rlarkv1alpha1.NodeList
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &list); err != nil {
		return nil, fmt.Errorf("list nodes: %w", err)
	}
	return list.Items, nil
}

// GetNode queries GET /api/v1/rlinf.io/v1alpha1/nodes/{name}?namespace={namespace}.
func (c *HTTPGatewayClient) GetNode(ctx context.Context, namespace, name string) (*rlarkv1alpha1.Node, error) {
	ns := strings.TrimSpace(namespace)
	n := strings.TrimSpace(name)
	if err := validatePathToken("namespace", ns); err != nil {
		return nil, err
	}
	if err := validatePathToken("node name", n); err != nil {
		return nil, err
	}
	path := nodesAPIPath + "/" + url.PathEscape(n) + "?namespace=" + url.QueryEscape(ns)
	var node rlarkv1alpha1.Node
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &node); err != nil {
		return nil, fmt.Errorf("get node %s/%s: %w", ns, n, err)
	}
	return &node, nil
}

// CreateJob posts a Job to POST /api/v1/rlinf.io/v1alpha1/jobs.
func (c *HTTPGatewayClient) CreateJob(ctx context.Context, job *rlarkv1alpha1.Job) (*rlarkv1alpha1.Job, error) {
	if job == nil {
		return nil, errors.New("create job: job is nil")
	}
	var created rlarkv1alpha1.Job
	if err := c.doJSON(ctx, http.MethodPost, jobsAPIPath, job, &created); err != nil {
		return nil, fmt.Errorf("create job %q: %w", job.Name, err)
	}
	return &created, nil
}

// GetJob queries GET /api/v1/rlinf.io/v1alpha1/jobs/{name}.
func (c *HTTPGatewayClient) GetJob(ctx context.Context, name string) (*rlarkv1alpha1.Job, error) {
	n := strings.TrimSpace(name)
	if err := validatePathToken("job name", n); err != nil {
		return nil, err
	}
	var job rlarkv1alpha1.Job
	if err := c.doJSON(ctx, http.MethodGet, jobsAPIPath+"/"+url.PathEscape(n), nil, &job); err != nil {
		return nil, fmt.Errorf("get job %q: %w", n, err)
	}
	return &job, nil
}

// SuspendJob sends PATCH /api/v1/rlinf.io/v1alpha1/jobs/{name} with {"spec":{"suspended":true}}.
func (c *HTTPGatewayClient) SuspendJob(ctx context.Context, name string) (*rlarkv1alpha1.Job, error) {
	n := strings.TrimSpace(name)
	if err := validatePathToken("job name", n); err != nil {
		return nil, err
	}
	patch := map[string]any{"spec": map[string]any{"suspended": true}}
	var job rlarkv1alpha1.Job
	if err := c.doJSON(ctx, http.MethodPatch, jobsAPIPath+"/"+url.PathEscape(n), patch, &job); err != nil {
		return nil, fmt.Errorf("suspend job %q: %w", n, err)
	}
	return &job, nil
}

func (c *HTTPGatewayClient) doJSON(ctx context.Context, method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if token := cmp.Or(BearerTokenFromContext(ctx), c.token); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode/100 != 2 {
		return readGatewayError(method, path, resp)
	}
	if out == nil {
		return nil
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

func readGatewayError(method, path string, resp *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	var envelope struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(data, &envelope)
	message := cmp.Or(envelope.Message, envelope.Error, strings.TrimSpace(string(data)), resp.Status)
	return &GatewayError{
		StatusCode: resp.StatusCode,
		Method:     method,
		Path:       path,
		Message:    message,
	}
}

func validatePathToken(kind, value string) error {
	if value == "" {
		return fmt.Errorf("%s is required", kind)
	}
	if value == "." || value == ".." || strings.ContainsAny(value, `/\?#`) {
		return fmt.Errorf("%s %q contains invalid characters", kind, value)
	}
	return nil
}
