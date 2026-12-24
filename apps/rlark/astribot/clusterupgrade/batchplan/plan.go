// Package batchplan reads an UpgradeJob and plans the upgrade of each Cluster it asks for.
package batchplan

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/memberlease"
	yaml "go.yaml.in/yaml/v3"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	configKind                = "BatchDeployConfig"
	configAPIVersion          = "astribot.rlark.io/v1alpha1"
	ManagedBatchAnnotation    = "rlark.io/managed-upgrade-batch"
	ChildClusterUIDAnnotation = "rlark.io/upgrade-target-cluster-uid"
)

// The Unknown fields are refused, but only once the configuration turns out to be an envelope.
type managedConfig struct {
	ExecutorImage string         `yaml:"executorImage"`
	DeployConfig  string         `yaml:"deployConfig"`
	Unknown       map[string]any `yaml:",inline"`
}

type batchConfig struct {
	APIVersion string         `yaml:"apiVersion"`
	Kind       string         `yaml:"kind"`
	Stock      *string        `yaml:"stockDeployConfig"`
	Managed    *managedConfig `yaml:"managed"`
	Unknown    map[string]any `yaml:",inline"`
}

// Plan plans nothing for the stock or managed members whose part of the
// configuration is nil.
type Plan struct {
	batchConfig
	clusterNames  []string
	selector      labels.Selector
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
	plan := Plan{
		batchConfig: batch, clusterNames: spec.ClusterNames, selector: labels.Everything(),
		stockImage: spec.Image, timeout: spec.Strategy.TimeoutSeconds,
	}
	if batch.Managed != nil {
		if clusterupgrade.ValidatePinnedImage(batch.Managed.ExecutorImage) != nil {
			return Plan{}, errors.New("managed executorImage must be pinned by sha256 digest")
		}
		plan.managedImages, err = clusterupgrade.ParseImagePlan(batch.Managed.DeployConfig, clusterupgrade.ManagedNodeMode)
		if err != nil {
			return Plan{}, fmt.Errorf("managed DeployConfig: %w", err)
		}
	}
	if len(spec.ClusterNames) == 0 && spec.ClusterSelector != nil {
		if plan.selector, err = metav1.LabelSelectorAsSelector(spec.ClusterSelector); err != nil {
			return Plan{}, fmt.Errorf("invalid upgrade cluster selector: %w", err)
		}
	}
	return plan, nil
}

// decodeBatchConfig returns a plain DeployConfig as the stock part of a batch
// without Kind. The Agent or the installer validates it for each member.
func decodeBatchConfig(config string) (batchConfig, error) {
	var batch batchConfig
	decoder := yaml.NewDecoder(strings.NewReader(config))
	if err := decoder.Decode(&batch); err != nil && err != io.EOF {
		return batchConfig{}, errors.New("invalid upgrade configuration YAML")
	}
	if batch.Kind != configKind && batch.APIVersion != configAPIVersion {
		return batchConfig{Stock: &config}, nil
	}
	if decoder.Decode(new(yaml.Node)) != io.EOF {
		return batchConfig{}, errors.New("BatchDeployConfig must contain exactly one YAML document")
	}
	unknownFields := len(batch.Unknown) > 0 || (batch.Managed != nil && len(batch.Managed.Unknown) > 0)
	if unknownFields || batch.Kind != configKind || batch.APIVersion != configAPIVersion {
		return batchConfig{}, errors.New("invalid Astribot BatchDeployConfig")
	}
	if batch.Stock == nil || *batch.Stock == "" {
		return batch, nil
	}
	return batch, clusterupgrade.ValidateStockConfig(*batch.Stock, "stock batch")
}

// Selects reports whether the batch asks for the cluster: names win over the selector, as in the upstream controller.
func (p Plan) Selects(cluster rlark.Cluster) bool {
	if len(p.clusterNames) > 0 {
		return slices.Contains(p.clusterNames, cluster.Name)
	}
	return p.selector.Matches(labels.Set(cluster.Labels))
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
		GrantLifetime: 2*time.Duration(p.timeout)*time.Second + memberlease.ExecutorHandoff,
	}, nil
}

// Preflight stops an Astribot target before the stock installer can run. A
// batch passes while one of its targets can be upgraded.
func Preflight(spec rlark.UpgradeJobSpec, clusters []rlark.Cluster) error {
	plan, err := Parse(spec)
	if err != nil {
		return err
	}
	targets := spec.ClusterNames
	if len(targets) == 0 {
		for _, cluster := range clusters {
			if plan.Selects(cluster) {
				targets = append(targets, cluster.Name)
			}
		}
		slices.Sort(targets)
	}
	if len(targets) == 0 {
		return errors.New("no clusters match the upgrade targets")
	}
	var rejected []error
	for _, name := range targets {
		at := slices.IndexFunc(clusters, func(cluster rlark.Cluster) bool { return cluster.Name == name })
		if at < 0 {
			rejected = append(rejected, fmt.Errorf("upgrade target cluster %s does not exist", name))
		} else if _, err := plan.ForCluster(clusters[at]); err != nil {
			rejected = append(rejected, fmt.Errorf("upgrade target %s: %w", name, err))
		}
	}
	if len(rejected) == len(targets) {
		return errors.Join(rejected...)
	}
	return nil
}
