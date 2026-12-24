package stations

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// MemberReader gets a path of a member cluster's API server, through that cluster's agent.
type MemberReader func(ctx context.Context, agent, path string) (*http.Response, error)

// noReadLimit is for lists that are as long as the cluster makes them.
const noReadLimit = math.MaxInt64

// readObject decodes the JSON answer of path, of at most limit bytes, into object. The status is 0 when no answer came.
func (read MemberReader) readObject(ctx context.Context, agent, path string, limit int64, object any) (int, error) {
	response, err := read(ctx, agent, path)
	if err != nil {
		return 0, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return response.StatusCode, fmt.Errorf("member Kubernetes API returned HTTP %d", response.StatusCode)
	}
	return response.StatusCode, json.NewDecoder(io.LimitReader(response.Body, limit)).Decode(object)
}

// nodeMetadata reads the metadata of the member's Node name.
func (read MemberReader) nodeMetadata(ctx context.Context, agent, name string) (metav1.ObjectMeta, int, error) {
	var node metav1.PartialObjectMetadata
	status, err := read.readObject(ctx, agent, "/api/v1/nodes/"+name, 1<<20, &node)
	if err == nil && node.Name != name {
		err = fmt.Errorf("member Kubernetes API returned Node %q for %q", node.Name, name)
	}
	return node.ObjectMeta, status, err
}

// queryHardware asks the member's Prometheus of the hardware Addon and decodes its answer of at most limit bytes.
func (read MemberReader) queryHardware(ctx context.Context, agent, endpoint string, params url.Values, limit int64, answer any) error {
	const api = "/api/v1/namespaces/rlark-system/services/http:hardware-prometheus:http/proxy/api/v1/"
	_, err := read.readObject(ctx, agent, api+endpoint+"?"+params.Encode(), limit, answer)
	return err
}
