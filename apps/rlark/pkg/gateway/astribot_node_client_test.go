package gateway

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	"github.com/rlinf/rlark/api/kubeclients/clientset/versioned"
	rlarkclient "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/typed/rlark.io/v1alpha1"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

// nodeClient is a management API that serves Nodes as the test's accessor does. The generated fake holds one lock over
// every call, which a test of concurrent requests cannot use.
type nodeClient struct {
	versioned.Interface
	api nodeAPI
}

type nodeAPI struct {
	rlarkclient.RlinfV1alpha1Interface
	accessor *resourceAccessor
}

type nodesIn struct {
	rlarkclient.NodeInterface
	accessor  *resourceAccessor
	namespace string
}

// serveNodes has our handlers, which use the typed client, meet the Nodes the official ones find in the accessors.
func serveNodes(g *Gateway) {
	g.kubeClient = nodeClient{api: nodeAPI{accessor: g.accessors["nodes"]}}
}

func (c nodeClient) RlinfV1alpha1() rlarkclient.RlinfV1alpha1Interface { return c.api }

func (a nodeAPI) Nodes(namespace string) rlarkclient.NodeInterface {
	return nodesIn{accessor: a.accessor, namespace: namespace}
}

func (n nodesIn) Get(ctx context.Context, name string, opts metav1.GetOptions) (*rlarkv1alpha1.Node, error) {
	return answeredAs[*rlarkv1alpha1.Node](n.accessor.get(ctx, n.namespace, name, opts))
}

func (n nodesIn) List(ctx context.Context, opts metav1.ListOptions) (*rlarkv1alpha1.NodeList, error) {
	return answeredAs[*rlarkv1alpha1.NodeList](n.accessor.list(ctx, n.namespace, opts))
}

func (n nodesIn) Patch(
	ctx context.Context, name string, _ types.PatchType, data []byte, _ metav1.PatchOptions, _ ...string,
) (*rlarkv1alpha1.Node, error) {
	return answeredAs[*rlarkv1alpha1.Node](n.accessor.patch(ctx, n.namespace, name, data))
}

func answeredAs[T any](object any, err error) (T, error) {
	if err != nil {
		var none T
		return none, err
	}
	return object.(T), nil
}
