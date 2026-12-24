// Package robotbatch is the wire format of the requests that name several robots, for the Gateway and rlarkctl.
package robotbatch

// Ref names a robot by its management Node. NodeUID is for the requests that are of one machine only.
type Ref struct {
	Namespace string `json:"namespace" binding:"required"`
	Name      string `json:"name" binding:"required"`
	NodeUID   string `json:"node_uid,omitempty"`
}

// Result is what became of one robot: an HTTP status, and why when it was not done.
type Result struct {
	Ref
	Status int    `json:"status"`
	Reason string `json:"reason"`
}
