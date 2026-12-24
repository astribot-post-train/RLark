package clusterupgrade

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusteragent"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/memberlease"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/pinnedhttp"

	appsv1 "k8s.io/api/apps/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	PolicyConfigMap = "rlark-agent-upgrade-policy"
	ClusterOnlyMode = "astribot-cluster-only"
	ManagedNodeMode = "astribot-managed-node"

	// StockStateName is the ConfigMap that records the installed stock release, and StockAttemptKey its attempt.
	StockStateName  = "rlark-state"
	StockAttemptKey = "upgrade-attempt-uid"
)

// JobPolicy is provisioned by a member cluster administrator. UpgradeJob
// callers cannot select the policy or grant an image the executor's identity.
type JobPolicy struct {
	ExecutorImage string
	Deployment    string
	Mode          string
	// Broker is set in ManagedNodeMode only.
	Broker BrokerTrust
}

// BrokerTrust is where the node image broker listens; HTTP trusts only its CA.
type BrokerTrust struct {
	Origin *url.URL
	HTTP   *http.Client
}

// Executor is what may run the attempt of childUID.
func (p JobPolicy) Executor(childUID string) memberlease.ApprovedExecutor {
	if p.Mode == DriverStock {
		return memberlease.LockedStockExecutor(p.ExecutorImage, childUID)
	}
	return memberlease.ImageOnlyExecutor(p.ExecutorImage, childUID)
}

func parseBrokerTrust(origin, caPEM string) (BrokerTrust, error) {
	parsed, err := url.Parse(origin)
	bareHTTPS := err == nil && parsed.Hostname() != "" && *parsed == url.URL{Scheme: "https", Host: parsed.Host}
	if !bareHTTPS {
		return BrokerTrust{}, errors.New("a valid HTTPS origin is required for the node image broker")
	}
	client, err := pinnedhttp.Client([]byte(caPEM), 15*time.Second)
	if err != nil {
		return BrokerTrust{}, errors.New("a trusted CA is required for the node image broker")
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return BrokerTrust{Origin: parsed, HTTP: client}, nil
}

// ResolveJobPolicy returns a nil policy when the member has neither the Astribot
// lease nor an executor policy. The caller still has to check stock eligibility.
func ResolveJobPolicy(ctx context.Context, kube client.Reader) (*JobPolicy, error) {
	var config corev1.ConfigMap
	err := kube.Get(ctx, client.ObjectKey{Namespace: apis.Namespace, Name: PolicyConfigMap}, &config)
	if apierrors.IsNotFound(err) {
		var lease coordinationv1.Lease
		err = kube.Get(ctx, client.ObjectKey{Namespace: apis.Namespace, Name: memberlease.LeaseName}, &lease)
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		if err != nil {
			return nil, fmt.Errorf("verify member upgrade mode: %w", err)
		}
		return nil, errors.New("member has an Astribot upgrade lease but no enabled executor policy")
	}
	if err != nil {
		return nil, fmt.Errorf("read member upgrade policy: %w", err)
	}
	mode := config.Data["mode"]
	imageOnly := mode == ClusterOnlyMode || mode == ManagedNodeMode
	namesDeployment := len(validation.IsDNS1123Subdomain(config.Data["deployment"])) == 0
	if mode != DriverStock && !(imageOnly && namesDeployment) {
		return nil, errors.New("invalid member upgrade mode or Deployment")
	}
	image := config.Data["executorImage"]
	if ValidatePinnedImage(image) != nil {
		return nil, errors.New("member upgrade policy requires a digest-pinned executor image")
	}
	policy := &JobPolicy{ExecutorImage: image, Deployment: config.Data["deployment"], Mode: mode}
	if mode == ManagedNodeMode {
		if policy.Broker, err = parseBrokerTrust(config.Data["brokerOrigin"], config.Data["brokerCA"]); err != nil {
			return nil, err
		}
	}
	return policy, nil
}

// Validate is what the Agent requires of an attempt before it creates the Job.
func (p JobPolicy) Validate(ctx context.Context, kube client.Reader, image, config string) error {
	if image != p.ExecutorImage {
		return memberlease.ErrUntrustedImage
	}
	if p.Mode == DriverStock {
		return ValidateStockConfig(config, "locked stock upgrade")
	}
	if _, err := ParseImagePlan(config, p.Mode); err != nil {
		return err
	}
	if p.Mode == ManagedNodeMode {
		return nil
	}
	return ValidateClusterOnly(ctx, kube)
}

func ValidateClusterOnly(ctx context.Context, kube client.Reader) error {
	var workloads appsv1.DaemonSetList
	if err := kube.List(ctx, &workloads, client.InNamespace(apis.Namespace)); err != nil {
		return err
	}
	for _, ds := range workloads.Items {
		runsNodeMode := func(container corev1.Container) bool { return clusteragent.RunsMode(container, "node") }
		if ds.Name == nodeagent.Name || slices.ContainsFunc(ds.Spec.Template.Spec.Containers, runsNodeMode) {
			return errors.New("cluster-only upgrade cannot change a member with node Agents")
		}
	}
	return nil
}
