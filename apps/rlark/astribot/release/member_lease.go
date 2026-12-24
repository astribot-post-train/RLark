package release

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/memberlease"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// holdMembers serializes release writes against upgrade jobs on each member: a run with a tree states every member of the
// site (Site.Installed), one that goes back those of its record.
func (r *Run) holdMembers(ctx context.Context) (context.Context, func(), error) {
	work, stop := context.WithCancelCause(ctx)
	runID := uuid.NewString()
	r.memberGuards = map[string]*memberlease.Guard{}
	release := func() {
		stop(context.Canceled)
		defer clear(r.memberGuards)
		// In the reverse of the order they were taken (sorted by cluster).
		for _, name := range slices.Backward(slices.Sorted(maps.Keys(r.memberGuards))) {
			call, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			if err := r.memberGuards[name].Release(call); err != nil {
				r.log.printf("could not release member upgrade lease: %v", err)
			}
			cancel()
		}
	}
	for _, name := range slices.Sorted(maps.Keys(r.Desired.Clusters)) {
		member := r.Site.Members[name]
		if err := createMemberLease(work, member); err != nil {
			release()
			return ctx, nil, fmt.Errorf("cluster %s: prepare member release lease: %w", name, err)
		}
		leases := member.CoordinationV1().Leases(apis.Namespace)
		guard, held, err := memberlease.Acquire(work, leases, memberlease.ReleaseHolder+runID, runID, func(ctx context.Context, holder, executor string) (bool, error) {
			return memberlease.ExecutorExited(ctx, member, holder, executor, "")
		})
		if err != nil {
			release()
			return ctx, nil, fmt.Errorf("cluster %s: %w", name, err)
		}
		r.memberGuards[name] = guard
		context.AfterFunc(held, func() { stop(context.Cause(held)) })
	}
	return work, release, nil
}

// createMemberLease makes the member Lease where there is none. It runs under the site lock, before any member write.
func createMemberLease(ctx context.Context, member kubernetes.Interface) error {
	_, err := member.CoordinationV1().Leases(apis.Namespace).Create(ctx, &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{
		Name: memberlease.LeaseName, Namespace: apis.Namespace,
	}}, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		return nil
	}
	return err
}

// memberLease is asked before each write into cluster: it fails once the run no longer holds its member lease
// (holdMembers took them all).
func (r *Run) memberLease(cluster string) func(context.Context) error {
	return func(ctx context.Context) error {
		if err := r.memberGuards[cluster].Check(ctx); err != nil {
			return fmt.Errorf("cluster %s: %w", cluster, err)
		}
		return nil
	}
}
