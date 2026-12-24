package clusterupgrade

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/rlarkadm/types"
	yamlv3 "go.yaml.in/yaml/v3"
	"k8s.io/apimachinery/pkg/util/validation"
	yaml "sigs.k8s.io/yaml"
)

const (
	BatchConfigKind           = "BatchDeployConfig"
	BatchConfigAPIVersion     = "astribot.rlark.io/v1alpha1"
	ManagedBatchAnnotation    = "rlark.io/managed-upgrade-batch"
	ChildClusterUIDAnnotation = "rlark.io/upgrade-target-cluster-uid"
)

type ManagedBatchConfig struct {
	ExecutorImage string `json:"executorImage"`
	DeployConfig  string `json:"deployConfig"`
}

type batchConfig struct {
	APIVersion string              `json:"apiVersion"`
	Kind       string              `json:"kind"`
	Stock      *string             `json:"stockDeployConfig,omitempty"`
	Managed    *ManagedBatchConfig `json:"managed,omitempty"`
}

type BatchPlan struct {
	defaultImage, plainDeployConfig string
	timeout                         int64
	batch                           *batchConfig
	managedImages                   ImagePlan
}

// BatchTarget is what the batch plans for one Cluster. Images and GrantLifetime
// are set for a managed member only.
type BatchTarget struct {
	ExecutorImage, DeployConfig string
	Managed                     bool
	Images                      ImagePlan
	GrantLifetime               time.Duration
}

// ParseBatchPlan preserves the existing stock input and accepts a versioned
// envelope for batches containing managed members. The envelope is resolved
// before constructing each upstream ClusterUpgradeJob.
func ParseBatchPlan(spec rlark.UpgradeJobSpec) (BatchPlan, error) {
	if spec.Image == "" {
		return BatchPlan{}, errors.New("spec.image is required")
	}
	plan := BatchPlan{defaultImage: spec.Image, plainDeployConfig: spec.ConfigPatch, timeout: spec.Strategy.TimeoutSeconds}
	var meta struct {
		Kind       string `yaml:"kind"`
		APIVersion string `yaml:"apiVersion"`
	}
	decoder := yamlv3.NewDecoder(strings.NewReader(spec.ConfigPatch))
	if err := decoder.Decode(&meta); err != nil && err != io.EOF {
		return BatchPlan{}, errors.New("invalid upgrade configuration YAML")
	}
	if meta.Kind != BatchConfigKind && meta.APIVersion != BatchConfigAPIVersion {
		return plan, nil
	}
	if decoder.Decode(new(yamlv3.Node)) != io.EOF {
		return BatchPlan{}, errors.New("BatchDeployConfig must contain exactly one YAML document")
	}
	var batch batchConfig
	if err := yaml.UnmarshalStrict([]byte(spec.ConfigPatch), &batch); err != nil ||
		batch.Kind != BatchConfigKind || batch.APIVersion != BatchConfigAPIVersion {
		return BatchPlan{}, errors.New("invalid Astribot BatchDeployConfig")
	}
	if batch.Stock != nil && *batch.Stock != "" {
		if err := validateStockConfig(*batch.Stock, "stock batch"); err != nil {
			return BatchPlan{}, err
		}
	}
	if batch.Managed != nil {
		if ValidatePinnedImage(batch.Managed.ExecutorImage) != nil {
			return BatchPlan{}, errors.New("managed executorImage must be pinned by sha256 digest")
		}
		images, err := ParseImagePlan(batch.Managed.DeployConfig, ManagedNodeMode)
		if err != nil {
			return BatchPlan{}, fmt.Errorf("managed DeployConfig: %w", err)
		}
		plan.managedImages = images
	}
	plan.batch = &batch
	return plan, nil
}

// validateStockConfig keeps the parser's details, which may quote the configuration, out of the error.
func validateStockConfig(config, label string) error {
	stock, err := types.ParseDeployConfig([]byte(config))
	if err != nil {
		return fmt.Errorf("invalid DeployConfig for %s", label)
	}
	return stock.ValidateStockUpgrade(label)
}

func (p BatchPlan) ForCluster(cluster rlark.Cluster) (BatchTarget, error) {
	if cluster.Annotations[DriverAnnotation] == DriverImageOnly {
		return p.managedTarget(cluster)
	}
	if err := ValidateStockTarget(cluster); err != nil {
		return BatchTarget{}, err
	}
	if p.batch == nil {
		return BatchTarget{ExecutorImage: p.defaultImage, DeployConfig: p.plainDeployConfig}, nil
	}
	if p.batch.Stock == nil {
		return BatchTarget{}, errors.New("the batch has no stockDeployConfig for a stock member")
	}
	return BatchTarget{ExecutorImage: p.defaultImage, DeployConfig: *p.batch.Stock}, nil
}

func (p BatchPlan) managedTarget(cluster rlark.Cluster) (BatchTarget, error) {
	if p.batch == nil {
		// An unsupported field is the more specific error to report.
		if _, err := ParseImagePlan(p.plainDeployConfig, ClusterOnlyMode); err != nil {
			return BatchTarget{}, err
		}
	}
	if p.batch == nil || p.batch.Managed == nil {
		return BatchTarget{}, errors.New("managed upgrade requires an Astribot BatchDeployConfig")
	}
	optedIn := cluster.Annotations[ManagedBatchAnnotation] == "enabled" && cluster.DeletionTimestamp == nil
	ownNamespace := cluster.Spec.AgentNamespace == cluster.Name && len(validation.IsDNS1123Label(cluster.Name)) == 0
	nodeAgents := cluster.Spec.NodeAgents != nil && cluster.Spec.NodeAgents.Enabled
	if !optedIn || !ownNamespace || !nodeAgents {
		return BatchTarget{}, errors.New("managed batch upgrades are not enabled for this cluster")
	}
	if ValidatePinnedImage(cluster.Spec.NodeAgents.Image) != nil {
		return BatchTarget{}, errors.New("the current node Agent image must be pinned by sha256 digest")
	}
	lifetime, err := managedGrantTTL(p.timeout)
	if err != nil {
		return BatchTarget{}, err
	}
	return BatchTarget{
		ExecutorImage: p.batch.Managed.ExecutorImage, DeployConfig: p.batch.Managed.DeployConfig,
		Managed: true, Images: p.managedImages, GrantLifetime: lifetime,
	}, nil
}

// managedGrantTTL covers the Job and its rollback buffer.
func managedGrantTTL(timeout int64) (time.Duration, error) {
	if timeout == 0 {
		timeout = 600
	}
	if timeout < 60 || timeout > 3600 {
		return 0, errors.New("managed upgrade timeout must be between 60 and 3600 seconds")
	}
	return time.Duration(2*timeout+leaseDurationSeconds+60) * time.Second, nil
}
