package stations

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
)

// MemberReader gets a path of a member cluster's API server, through that cluster's agent.
type MemberReader func(ctx context.Context, agent, path string) (*http.Response, error)

// noReadLimit is for lists that are as long as the cluster makes them.
const noReadLimit = math.MaxInt64

// nodeReadLimit is more than the API server stores of one object.
const nodeReadLimit = 4 << 20

// ReadObject decodes the JSON answer of path, of at most limit bytes, into object. The status is 0 when no answer came.
func (read MemberReader) ReadObject(ctx context.Context, agent, path string, limit int64, object any) (int, error) {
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

// ObjectReader decodes the JSON answer of a path of one cluster's API server into object. The status is 0 when no
// answer came.
type ObjectReader func(ctx context.Context, path string, object any) (status int, err error)

// Of reads the cluster of the agent.
func (read MemberReader) Of(agent string) ObjectReader {
	return func(ctx context.Context, path string, object any) (int, error) {
		return read.ReadObject(ctx, agent, path, noReadLimit, object)
	}
}

// NodeMetadata reads the metadata of the member's Node name; the status is 0 when no answer came.
func (read MemberReader) NodeMetadata(ctx context.Context, agent, name string) (metav1.ObjectMeta, int, error) {
	var node metav1.PartialObjectMetadata
	status, err := read.ReadObject(ctx, agent, "/api/v1/nodes/"+url.PathEscape(name), nodeReadLimit, &node)
	return node.ObjectMeta, status, err
}

// MemberNodes is what the routes about a member cluster's Nodes share: who may ask of a Node, and how its cluster is read.
type MemberNodes struct {
	AuthorizeNode  func(*gin.Context, string, string) bool
	ReadMember     MemberReader
	RespondRefusal func(*gin.Context, *refuse.Refusal)
}

// RobotCluster authorizes the request's node and names its cluster; it asks nothing of that cluster.
func (r MemberNodes) RobotCluster(c *gin.Context) (string, bool) {
	namespace := c.Query("namespace")
	if !r.AuthorizeNode(c, namespace, c.Param("name")) {
		return "", false
	}
	agent, ok := strings.CutPrefix(namespace, apis.RLarkAgentNamespacePrefix)
	if !ok {
		r.RespondRefusal(c, refuse.Invalid("namespace is the robot's cluster ("+apis.RLarkAgentNamespacePrefix+"<cluster>)"))
	}
	return agent, ok
}
