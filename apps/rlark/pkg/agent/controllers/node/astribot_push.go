package node

import (
	"context"

	"sigs.k8s.io/controller-runtime/pkg/client"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
)

// nodeReport is one report of a node onto its management Node, written as a merge patch of only the fields the
// report owns: a full Update from an agent built against an older NodeSpec would drop the fields it does not know,
// such as the spec.displayName an administrator set.
type nodeReport struct {
	before client.Patch
	tenant string
}

func beginNodeReport(mgmtNode *rlarkv1alpha1.Node) nodeReport {
	return nodeReport{before: client.MergeFrom(mgmtNode.DeepCopy()), tenant: mgmtNode.Labels[tenant.IDLabel]}
}

// patch writes the report. The gateway writes the tenant onto every object it stores; the node has no such label,
// and the report must not take it off the management Node.
func (r nodeReport) patch(ctx context.Context, management client.Client, mgmtNode *rlarkv1alpha1.Node) error {
	if _, reported := mgmtNode.Labels[tenant.IDLabel]; !reported && r.tenant != "" {
		mgmtNode.Labels[tenant.IDLabel] = r.tenant
	}
	return management.Patch(ctx, mgmtNode, r.before)
}
