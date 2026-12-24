package controller

import (
	"fmt"
	"strconv"
	"strings"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// nodeNumber is the number of a node of a class. Machines whose bodies have the same number share its value: the
// second is duplicate 2, the third 3.
type nodeNumber struct{ value, duplicate int }

// format writes the value by the decimal verb of format, and which duplicate it is after the separator.
func (n nodeNumber) format(format, separator string) string {
	text := fmt.Sprintf(format, n.value)
	if n.duplicate > 1 {
		text += separator + strconv.Itoa(n.duplicate)
	}
	return text
}

// namedNumber is the number a node's name carries by its class's naming.
func namedNumber(class *stationv1alpha1.NodeClass, name string) (number nodeNumber, numbered bool) {
	if class.Spec.Naming == nil {
		return nodeNumber{}, false
	}
	// fmt.Sscanf reads no more digits than the verb's width: "%02d" reads 33 of 336.
	prefix, rest, _ := strings.Cut(class.Spec.Naming.NodeName, "%")
	_, suffix, _ := strings.Cut(rest, "d")
	base, duplicate := name, 1
	if i := strings.LastIndex(name, "-"); i > len(prefix) {
		if parsed, err := strconv.Atoi(name[i+1:]); err == nil && parsed > 1 {
			base, duplicate = name[:i], parsed
		}
	}
	value, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(base, prefix), suffix))
	return nodeNumber{value, duplicate}, err == nil && fmt.Sprintf(class.Spec.Naming.NodeName, value) == base
}
