package gateway

// nodeMergePatch wraps what a patch-labels request gives, labels, taints or both, into a patch of a Kubernetes Node.
func nodeMergePatch(body nodeLabelsPatchBody) map[string]any {
	patch := map[string]any{}
	if len(body.Labels) > 0 {
		patch["metadata"] = map[string]any{"labels": body.Labels}
	}
	if body.Taints != nil {
		patch["spec"] = map[string]any{"taints": *body.Taints}
	}
	return patch
}
