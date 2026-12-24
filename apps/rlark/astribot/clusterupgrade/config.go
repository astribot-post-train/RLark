package clusterupgrade

import (
	_ "crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/distribution/reference"
	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm/types"
	yaml "go.yaml.in/yaml/v3"
)

// DriverAnnotation is set in the management Cluster's deployment declaration.
// An entry selects the image-only Astribot protocol instead of the stock install.
const (
	DriverAnnotation = "rlark.io/upgrade-driver"
	DriverImageOnly  = "astribot-image-only"
	DriverStock      = "stock"
)

type Images struct {
	Agent string
	Tools string
}

type FieldError struct{ Field string }

func (e *FieldError) Error() string { return "unsupported DeployConfig field " + e.Field }

// ImagePlan is all that an image-only upgrade may change. NodeImage is empty
// outside ManagedNodeMode.
type ImagePlan struct {
	Target    Images
	NodeImage string
}

// ParseImagePlan accepts only the image changes of mode; the executor reads
// every other field from the live Kubernetes objects. Require immutable image
// references to make readiness checks and rollback deterministic.
func ParseImagePlan(input, mode string) (ImagePlan, error) {
	var document yaml.Node
	decoder := yaml.NewDecoder(strings.NewReader(input))
	if err := decoder.Decode(&document); err != nil {
		return ImagePlan{}, errors.New("invalid upgrade DeployConfig YAML")
	}
	if decoder.Decode(new(yaml.Node)) != io.EOF {
		return ImagePlan{}, errors.New("upgrade DeployConfig must contain one YAML document")
	}
	root, err := allowedFields(*document.Content[0], "", "apiVersion", "kind", "plane", "kubernetes")
	if err != nil {
		return ImagePlan{}, err
	}
	deployConfig := stringValue(root["apiVersion"]) == "rlark.io/v1alpha1" && stringValue(root["kind"]) == "DeployConfig"
	if !deployConfig || stringValue(root["plane"]) != "data" {
		return ImagePlan{}, errors.New("expected a data-plane rlark.io/v1alpha1 DeployConfig")
	}
	var plan ImagePlan
	images := map[string]*string{"agent-image": &plan.Target.Agent, "image": &plan.Target.Tools}
	if mode == ManagedNodeMode {
		images["node-agent-image"] = &plan.NodeImage
	}
	fields := slices.Sorted(maps.Keys(images))
	kubernetes, err := allowedFields(root["kubernetes"], "kubernetes.", fields...)
	if err != nil {
		return ImagePlan{}, err
	}
	for _, field := range fields {
		*images[field] = stringValue(kubernetes[field])
		if ValidatePinnedImage(*images[field]) != nil {
			return ImagePlan{}, fmt.Errorf("DeployConfig kubernetes.%s must be an image pinned by sha256 digest", field)
		}
	}
	return plan, nil
}

// allowedFields reads the YAML nodes because decoding into Go values drops null
// keys and resolves merge keys and aliases before they can be refused. It names
// a refused field only when it looks like one: the error is shown to users.
func allowedFields(mapping yaml.Node, prefix string, allowed ...string) (map[string]yaml.Node, error) {
	if mapping.Kind != yaml.MappingNode {
		return nil, errors.New("invalid upgrade DeployConfig mapping")
	}
	fields := map[string]yaml.Node{}
	for i := 0; i < len(mapping.Content); i += 2 {
		field := stringValue(*mapping.Content[i])
		if !fieldName.MatchString(strings.ToLower(field)) {
			return nil, errors.New("invalid upgrade DeployConfig field")
		}
		if _, duplicate := fields[field]; duplicate {
			return nil, errors.New("duplicate upgrade DeployConfig field")
		}
		if !slices.Contains(allowed, field) {
			return nil, &FieldError{Field: prefix + field}
		}
		fields[field] = *mapping.Content[i+1]
	}
	return fields, nil
}

// stringValue is empty for a node that is not a plain string.
func stringValue(node yaml.Node) string {
	if node.Tag != "!!str" {
		return ""
	}
	return node.Value
}

// ValidateStockTarget requires an explicit opt-in: the installer would rebuild
// the workloads of an Astribot member that nobody annotated.
func ValidateStockTarget(cluster rlark.Cluster) error {
	if cluster.Spec.NodeAgents != nil {
		return fmt.Errorf("upgrade target %s has managed node Agents and cannot use the stock installer", cluster.Name)
	}
	if cluster.Annotations[DriverAnnotation] != DriverStock {
		return fmt.Errorf("upgrade target %s must explicitly declare %s=%s to use the stock installer",
			cluster.Name, DriverAnnotation, DriverStock)
	}
	return nil
}

// ValidateStockConfig keeps the parser's details, which may quote the configuration, out of the error.
func ValidateStockConfig(config, label string) error {
	stock, err := types.ParseDeployConfig([]byte(config))
	if err != nil {
		return fmt.Errorf("invalid DeployConfig for %s", label)
	}
	return stock.ValidateStockUpgrade(label)
}

// ValidatePinnedImage requires an image reference with a sha256 digest.
func ValidatePinnedImage(value string) error {
	if named, err := reference.ParseNormalizedNamed(value); err == nil {
		if digested, ok := named.(reference.Digested); ok && digested.Digest().Algorithm().String() == "sha256" {
			return nil
		}
	}
	return errors.New("expected an image pinned by sha256 digest")
}
