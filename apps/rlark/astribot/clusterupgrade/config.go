package clusterupgrade

import (
	_ "crypto/sha256"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/distribution/reference"
	yaml "go.yaml.in/yaml/v3"
)

// DriverAnnotation is set in the management Cluster's deployment declaration.
// An entry selects the image-only Astribot protocol instead of the stock install.
const DriverAnnotation = "rlark.io/upgrade-driver"
const DriverImageOnly = "astribot-image-only"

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
	if len(document.Content) != 1 {
		return ImagePlan{}, errors.New("upgrade DeployConfig is required")
	}
	root, err := fields(document.Content[0], "", "apiVersion", "kind", "plane", "kubernetes")
	if err != nil {
		return ImagePlan{}, err
	}
	if !isString(root["apiVersion"], "rlark.io/v1alpha1") || !isString(root["kind"], "DeployConfig") || !isString(root["plane"], "data") {
		return ImagePlan{}, errors.New("expected a data-plane rlark.io/v1alpha1 DeployConfig")
	}
	allowed := []string{"agent-image", "image"}
	if mode == ManagedNodeMode {
		allowed = append(allowed, "node-agent-image")
	}
	images, err := fields(root["kubernetes"], "kubernetes.", allowed...)
	if err != nil {
		return ImagePlan{}, err
	}
	var plan ImagePlan
	if plan.Target.Agent, err = imageReference(images, "agent-image"); err != nil {
		return ImagePlan{}, err
	}
	if plan.Target.Tools, err = imageReference(images, "image"); err != nil {
		return ImagePlan{}, err
	}
	if mode == ManagedNodeMode {
		if plan.NodeImage, err = imageReference(images, "node-agent-image"); err != nil {
			return ImagePlan{}, err
		}
	}
	return plan, nil
}

func fields(n *yaml.Node, prefix string, allowed ...string) (map[string]*yaml.Node, error) {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil, errors.New("invalid upgrade DeployConfig mapping")
	}
	out := make(map[string]*yaml.Node, len(n.Content)/2)
	for i := 0; i < len(n.Content); i += 2 {
		key := n.Content[i]
		if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || !fieldName.MatchString(strings.ToLower(key.Value)) {
			return nil, errors.New("invalid upgrade DeployConfig field")
		}
		if _, duplicate := out[key.Value]; duplicate {
			return nil, errors.New("duplicate upgrade DeployConfig field")
		}
		if !slices.Contains(allowed, key.Value) {
			return nil, &FieldError{Field: prefix + key.Value}
		}
		out[key.Value] = n.Content[i+1]
	}
	return out, nil
}

func isString(n *yaml.Node, want string) bool {
	return n != nil && n.Kind == yaml.ScalarNode && n.Tag == "!!str" && n.Value == want
}

func imageReference(images map[string]*yaml.Node, field string) (string, error) {
	n := images[field]
	if n != nil && n.Kind == yaml.ScalarNode && n.Tag == "!!str" && ValidatePinnedImage(n.Value) == nil {
		return n.Value, nil
	}
	return "", fmt.Errorf("DeployConfig kubernetes.%s must be an image pinned by sha256 digest", field)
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
