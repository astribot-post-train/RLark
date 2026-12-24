// Package batchplan reads an UpgradeJob and plans the upgrade of each Cluster it asks for.
package batchplan

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	yamlv3 "go.yaml.in/yaml/v3"
	"k8s.io/apimachinery/pkg/util/validation"
	yaml "sigs.k8s.io/yaml"
)

const (
	configKind                = "BatchDeployConfig"
	configAPIVersion          = "astribot.rlark.io/v1alpha1"
	ManagedBatchAnnotation    = "rlark.io/managed-upgrade-batch"
	ChildClusterUIDAnnotation = "rlark.io/upgrade-target-cluster-uid"
)

type managedConfig struct {
	ExecutorImage string `json:"executorImage"`
	DeployConfig  string `json:"deployConfig"`
}

type batchConfig struct {
	APIVersion string         `json:"apiVersion"`
	Kind       string         `json:"kind"`
	Stock      *string        `json:"stockDeployConfig,omitempty"`
	Managed    *managedConfig `json:"managed,omitempty"`
}

// Plan plans nothing for the stock or managed members whose part of the
// configuration is nil.
type Plan struct {
	batchConfig
	stockImage    string
	timeout       int64
	managedImages clusterupgrade.ImagePlan
}

// Target is what the batch plans for one Cluster. Images and GrantLifetime
// are set for a managed member only.
type Target struct {
	ExecutorImage, DeployConfig string
	Managed                     bool
	Images                      clusterupgrade.ImagePlan
	GrantLifetime               time.Duration
}

// Parse reads the DeployConfig of a stock batch, as the console sends it, or the versioned envelope of a
// batch containing managed members, which is resolved before constructing each upstream ClusterUpgradeJob.
func Parse(spec rlark.UpgradeJobSpec) (Plan, error) {
	if spec.Image == "" {
		return Plan{}, errors.New("spec.image is required")
	}
	batch, err := decodeBatchConfig(spec.ConfigPatch)
	if err != nil {
		return Plan{}, err
	}
	plan := Plan{batchConfig: batch, stockImage: spec.Image, timeout: spec.Strategy.TimeoutSeconds}
	if batch.Managed != nil {
		if clusterupgrade.ValidatePinnedImage(batch.Managed.ExecutorImage) != nil {
			return Plan{}, errors.New("managed executorImage must be pinned by sha256 digest")
		}
		if plan.managedImages, err = clusterupgrade.ParseImagePlan(batch.Managed.DeployConfig, clusterupgrade.ManagedNodeMode); err != nil {
			return Plan{}, fmt.Errorf("managed DeployConfig: %w", err)
		}
	}
	return plan, nil
}

// decodeBatchConfig returns a plain DeployConfig as the stock part of a batch
// without Kind. The Agent or the installer validates it for each member.
func decodeBatchConfig(config string) (batchConfig, error) {
	var meta struct {
		Kind       string `yaml:"kind"`
		APIVersion string `yaml:"apiVersion"`
	}
	decoder := yamlv3.NewDecoder(strings.NewReader(config))
	if err := decoder.Decode(&meta); err != nil && err != io.EOF {
		return batchConfig{}, errors.New("invalid upgrade configuration YAML")
	}
	if meta.Kind != configKind && meta.APIVersion != configAPIVersion {
		return batchConfig{Stock: &config}, nil
	}
	if decoder.Decode(new(yamlv3.Node)) != io.EOF {
		return batchConfig{}, errors.New("BatchDeployConfig must contain exactly one YAML document")
	}
	var batch batchConfig
	if err := yaml.UnmarshalStrict([]byte(config), &batch); err != nil ||
		batch.Kind != configKind || batch.APIVersion != configAPIVersion {
		return batchConfig{}, errors.New("invalid Astribot BatchDeployConfig")
	}
	if batch.Stock == nil || *batch.Stock == "" {
		return batch, nil
	}
	return batch, clusterupgrade.ValidateStockConfig(*batch.Stock, "stock batch")
}

func (p Plan) ForCluster(cluster rlark.Cluster) (Target, error) {
	if cluster.Annotations[clusterupgrade.DriverAnnotation] == clusterupgrade.DriverImageOnly {
		return p.managedTarget(cluster)
	}
	if err := clusterupgrade.ValidateStockTarget(cluster); err != nil {
		return Target{}, err
	}
	if p.Stock == nil {
		return Target{}, errors.New("the batch has no stockDeployConfig for a stock member")
	}
	return Target{ExecutorImage: p.stockImage, DeployConfig: *p.Stock}, nil
}

func (p Plan) managedTarget(cluster rlark.Cluster) (Target, error) {
	if p.Kind == "" {
		// An unsupported field is the more specific reason to report.
		if _, err := clusterupgrade.ParseImagePlan(*p.Stock, clusterupgrade.ClusterOnlyMode); err != nil {
			return Target{}, err
		}
	}
	if p.Managed == nil {
		return Target{}, errors.New("managed upgrade requires an Astribot BatchDeployConfig")
	}
	optedIn := cluster.Annotations[ManagedBatchAnnotation] == "enabled" && cluster.DeletionTimestamp == nil
	ownNamespace := cluster.Spec.AgentNamespace == cluster.Name && len(validation.IsDNS1123Label(cluster.Name)) == 0
	nodeAgents := cluster.Spec.NodeAgents != nil && cluster.Spec.NodeAgents.Enabled
	if !optedIn || !ownNamespace || !nodeAgents {
		return Target{}, errors.New("managed batch upgrades are not enabled for this cluster")
	}
	if clusterupgrade.ValidatePinnedImage(cluster.Spec.NodeAgents.Image) != nil {
		return Target{}, errors.New("the current node Agent image must be pinned by sha256 digest")
	}
	// The schema states the minimum.
	if p.timeout > 3600 {
		return Target{}, errors.New("managed upgrade timeout must be at most 3600 seconds")
	}
	return Target{
		ExecutorImage: p.Managed.ExecutorImage, DeployConfig: p.Managed.DeployConfig,
		Managed: true, Images: p.managedImages,
		// The Job, its rollback and one Lease handoff.
		GrantLifetime: 2*time.Duration(p.timeout)*time.Second + clusterupgrade.ExecutorHandoff,
	}, nil
}
