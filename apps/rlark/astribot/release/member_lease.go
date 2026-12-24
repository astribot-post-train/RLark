package release

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	coordinationv1 "k8s.io/api/coordination/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// holdMembers serializes release writes against upgrade jobs on each member.
func (r *Run) holdMembers(ctx context.Context) (context.Context, func(), error) {
	work, stop := context.WithCancelCause(ctx)
	runID := uuid.NewString()
	members := map[string]ClusterState{}
	maps.Copy(members, r.Desired.Clusters)
	// A release with a tree may also update shared member RBAC.
	if r.Tree != nil {
		for cluster := range r.Site.Members {
			members[cluster] = r.Desired.Clusters[cluster]
		}
	}
	r.memberGuards = make(map[string]*clusterupgrade.Guard, len(members))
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
	for _, name := range slices.Sorted(maps.Keys(members)) {
		member := r.Site.Members[name]
		if err := createMemberLease(work, member); err != nil {
			release()
			return ctx, nil, fmt.Errorf("cluster %s: prepare member release lease: %w", name, err)
		}
		leases := member.CoordinationV1().Leases(clusterupgrade.Namespace)
		guard, held, err := clusterupgrade.Acquire(work, leases, "rlarkctl-release/"+runID, runID, func(ctx context.Context, holder, executor string) (bool, error) {
			return clusterupgrade.ExecutorExited(ctx, member, holder, executor, "", "")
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
	_, err := member.CoordinationV1().Leases(clusterupgrade.Namespace).Create(ctx, &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{
		Name: clusterupgrade.LeaseName, Namespace: clusterupgrade.Namespace,
	}}, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		return nil
	}
	return err
}

// checkMemberLease fails once the run no longer holds the lease of a member it writes to (holdMembers took them all).
func (r *Run) checkMemberLease(ctx context.Context, name string) error {
	if err := r.memberGuards[name].Check(ctx); err != nil {
		return fmt.Errorf("cluster %s: %w", name, err)
	}
	return nil
}

// memberLease checks before each write into cluster that the run still holds its member lease.
func (r *Run) memberLease(cluster string) func(context.Context) error {
	return func(ctx context.Context) error { return r.checkMemberLease(ctx, cluster) }
}
