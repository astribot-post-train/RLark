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
	var config struct {
		APIVersion string         `yaml:"apiVersion"`
		Kind       string         `yaml:"kind"`
		Plane      string         `yaml:"plane"`
		Kubernetes map[string]any `yaml:"kubernetes"`
		Others     map[string]any `yaml:",inline"`
	}
	decoder := yaml.NewDecoder(strings.NewReader(input))
	if decoder.Decode(&config) != nil {
		return ImagePlan{}, errors.New("invalid upgrade DeployConfig YAML")
	}
	if decoder.Decode(new(yaml.Node)) != io.EOF {
		return ImagePlan{}, errors.New("upgrade DeployConfig must contain one YAML document")
	}
	if err := allowFields(config.Others, ""); err != nil {
		return ImagePlan{}, err
	}
	if config.APIVersion != "rlark.io/v1alpha1" || config.Kind != "DeployConfig" || config.Plane != "data" {
		return ImagePlan{}, errors.New("expected a data-plane rlark.io/v1alpha1 DeployConfig")
	}
	var plan ImagePlan
	images := map[string]*string{"agent-image": &plan.Target.Agent, "image": &plan.Target.Tools}
	if mode == ManagedNodeMode {
		images["node-agent-image"] = &plan.NodeImage
	}
	fields := slices.Sorted(maps.Keys(images))
	if err := allowFields(config.Kubernetes, "kubernetes.", fields...); err != nil {
		return ImagePlan{}, err
	}
	for _, field := range fields {
		*images[field], _ = config.Kubernetes[field].(string)
		if ValidatePinnedImage(*images[field]) != nil {
			return ImagePlan{}, fmt.Errorf("DeployConfig kubernetes.%s must be an image pinned by sha256 digest", field)
		}
	}
	return plan, nil
}

// allowFields names a refused field only when it looks like one: the error is shown to users.
func allowFields(fields map[string]any, prefix string, allowed ...string) error {
	for _, field := range slices.Sorted(maps.Keys(fields)) {
		if slices.Contains(allowed, field) {
			continue
		}
		if !fieldName.MatchString(strings.ToLower(field)) {
			return errors.New("invalid upgrade DeployConfig field")
		}
		return &FieldError{Field: prefix + field}
	}
	return nil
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

func ValidatePinnedImage(value string) error {
	if named, err := reference.ParseNormalizedNamed(value); err == nil {
		if digested, ok := named.(reference.Digested); ok && digested.Digest().Algorithm().String() == "sha256" {
			return nil
		}
	}
	return errors.New("expected an image pinned by sha256 digest")
}
