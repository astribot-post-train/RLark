package release

import (
	"context"
	"os"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/memberlease"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/declared"
	"github.com/rlinf/rlark/apps/rlark/astribot/release/membercredential"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

func TestTheMemberLeaseIsMadeOnceAndKept(t *testing.T) {
	ctx := t.Context()
	member := fake.NewClientset()
	if err := createMemberLease(ctx, member); err != nil {
		t.Fatal(err)
	}
	leases := member.CoordinationV1().Leases(apis.Namespace)
	guard, work, err := memberlease.Acquire(ctx, leases, "rlarkctl-release/test", "test", neverExited)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = guard.Release(ctx) }()
	// A second run finds the Lease, and the holder keeps it.
	if err := createMemberLease(ctx, member); err != nil {
		t.Fatal(err)
	}
	if err := guard.Check(work); err != nil {
		t.Fatal(err)
	}
}

// The release's identity takes and gives back a member's Lease with what astribot/release/member-rbac.yaml grants it.
func TestTheReleaseHoldsTheMemberLeaseByItsOwnRBAC(t *testing.T) {
	assets := os.Getenv("KUBEBUILDER_ASSETS")
	if assets == "" {
		t.Skip("set KUBEBUILDER_ASSETS for the isolated Kubernetes API test")
	}
	environment := &envtest.Environment{BinaryAssetsDirectory: assets}
	config, err := environment.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := environment.Stop(); err != nil {
			t.Error(err)
		}
	})
	ctx := t.Context()
	admin, err := dynamic.NewForConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	rbac, err := os.ReadFile("../../../../" + membercredential.RBACFile)
	if err != nil {
		t.Fatal(err)
	}
	definitions, err := declared.Definitions(membercredential.RBACFile, rbac)
	if err != nil {
		t.Fatal(err)
	}
	memberConfig := rest.CopyConfig(config)
	memberConfig.Impersonate.UserName = "system:serviceaccount:" + agentNamespace + ":" + "rlark-release"
	member, err := kubernetes.NewForConfig(memberConfig)
	if err != nil {
		t.Fatal(err)
	}
	leases := member.CoordinationV1().Leases(apis.Namespace)
	if _, err := leases.Get(ctx, memberlease.LeaseName, metav1.GetOptions{}); !apierrors.IsForbidden(err) {
		t.Fatalf("the identity has Lease permissions before the file is written: %v", err)
	}
	if err := declared.Apply(ctx, admin, definitions, "member", nil); err != nil {
		t.Fatal(err)
	}
	if err := createMemberLease(ctx, member); err != nil {
		t.Fatal(err)
	}
	guard, _, err := memberlease.Acquire(ctx, leases, "rlarkctl-release/test", "test", neverExited)
	if err != nil {
		t.Fatal(err)
	}
	if err := guard.Release(ctx); err != nil {
		t.Fatal(err)
	}
}

func neverExited(context.Context, string, string) (bool, error) { return false, nil }
