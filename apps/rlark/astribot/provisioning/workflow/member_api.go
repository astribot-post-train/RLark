package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// memberRead reads path of a cluster's own API and answers its status, 0 when there was no answer, and its body. A body
// that breaks off is an error with the status it came with.
func (g *Service) memberRead(ctx context.Context, cluster, path string) (int, []byte, error) {
	response, err := g.hooks.ProxyKubeRequest(ctx, http.MethodGet, provisionAgentID(cluster), path, nil)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	return response.StatusCode, body, err
}

// memberGet reads path of a cluster's own API into into; false when the API has no such object.
func (g *Service) memberGet(ctx context.Context, cluster, path string, into any) (bool, error) {
	status, body, err := g.memberRead(ctx, cluster, path)
	switch {
	case status == http.StatusNotFound:
		return false, nil
	case err != nil:
		return false, err
	case status != http.StatusOK:
		return false, fmt.Errorf("%s answered %d", path, status)
	}
	return true, json.Unmarshal(body, into)
}
