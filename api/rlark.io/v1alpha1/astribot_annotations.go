package v1alpha1

import "strings"

// IsNodeCategoryKey reports whether key is a node's category or one of its
// category tags (rlark.io/node-category-<category>).
func IsNodeCategoryKey(key string) bool {
	return key == LabelNodeCategory || strings.HasPrefix(key, LabelNodeCategory+"-")
}

// NodeInUseAnnotation is a machine's in-use directory (/run/rlark/in-use) as
// its node Agent reports it on the Kubernetes Node: the names of the files
// there, sorted and joined by commas. Each file is one component that is
// busy on the machine, so an empty value says the machine is idle, and a
// Node without the annotation has not been reported yet and counts as in
// use. Whatever would disturb the machine from the cluster reads it.
const NodeInUseAnnotation = "rlark.io/in-use"

// NodeLinkAnnotation is the node's own link record (the station-gateway's
// link.json without when Station API last answered, JSON) as the node last
// reported it to Station API. Station API alone writes it, on the RLark Node.
const NodeLinkAnnotation = "rlark.io/link"
