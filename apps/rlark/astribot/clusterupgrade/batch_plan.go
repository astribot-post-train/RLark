package clusterupgrade

import (
	"cmp"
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

var errManagedBatchRequired = errors.New("managed upgrade requires an Astribot BatchDeployConfig")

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
	stockImage string
	timeout    int64
	// stock and managed are nil when the batch plans nothing for such members.
	stock         *string
	managed       *ManagedBatchConfig
	managedImages ImagePlan
	// noManaged is why a batch without managed refuses a managed member.
	noManaged error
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
	batch, err := decodeBatchConfig(spec.ConfigPatch)
	if err != nil {
		return BatchPlan{}, err
	}
	plan := BatchPlan{stockImage: spec.Image, timeout: spec.Strategy.TimeoutSeconds, noManaged: errManagedBatchRequired}
	if batch == nil {
		// An unsupported field is the more specific reason to report.
		_, err := ParseImagePlan(spec.ConfigPatch, ClusterOnlyMode)
		plan.stock, plan.noManaged = &spec.ConfigPatch, cmp.Or(err, errManagedBatchRequired)
		return plan, nil
	}
	plan.stock, plan.managed = batch.Stock, batch.Managed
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
	return plan, nil
}

// decodeBatchConfig returns nil for a plain stock DeployConfig.
func decodeBatchConfig(config string) (*batchConfig, error) {
	var meta struct {
		Kind       string `yaml:"kind"`
		APIVersion string `yaml:"apiVersion"`
	}
	decoder := yamlv3.NewDecoder(strings.NewReader(config))
	if err := decoder.Decode(&meta); err != nil && err != io.EOF {
		return nil, errors.New("invalid upgrade configuration YAML")
	}
	if meta.Kind != BatchConfigKind && meta.APIVersion != BatchConfigAPIVersion {
		return nil, nil
	}
	if decoder.Decode(new(yamlv3.Node)) != io.EOF {
		return nil, errors.New("BatchDeployConfig must contain exactly one YAML document")
	}
	var batch batchConfig
	if err := yaml.UnmarshalStrict([]byte(config), &batch); err != nil ||
		batch.Kind != BatchConfigKind || batch.APIVersion != BatchConfigAPIVersion {
		return nil, errors.New("invalid Astribot BatchDeployConfig")
	}
	return &batch, nil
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
	if p.stock == nil {
		return BatchTarget{}, errors.New("the batch has no stockDeployConfig for a stock member")
	}
	return BatchTarget{ExecutorImage: p.stockImage, DeployConfig: *p.stock}, nil
}

func (p BatchPlan) managedTarget(cluster rlark.Cluster) (BatchTarget, error) {
	if p.managed == nil {
		return BatchTarget{}, p.noManaged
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
	// The Gateway plans a request before the API server applies the schema's minimum and default.
	if p.timeout != 0 && (p.timeout < 60 || p.timeout > 3600) {
		return BatchTarget{}, errors.New("managed upgrade timeout must be between 60 and 3600 seconds")
	}
	return BatchTarget{
		ExecutorImage: p.managed.ExecutorImage, DeployConfig: p.managed.DeployConfig,
		Managed: true, Images: p.managedImages,
		// The Job, its rollback and one Lease handoff.
		GrantLifetime: time.Duration(2*p.timeout+executorHandoffSeconds) * time.Second,
	}, nil
}
