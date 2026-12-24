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
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/util/retry"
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
		if err := prepareMemberLease(work, member); err != nil {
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

// prepareMemberLease creates the member Lease where there is none. It runs under the site lock, before any member write.
func prepareMemberLease(ctx context.Context, member kubernetes.Interface) error {
	leases := member.CoordinationV1().Leases(clusterupgrade.Namespace)
	_, err := leases.Get(ctx, clusterupgrade.LeaseName, metav1.GetOptions{})
	exists := err == nil
	if err != nil && !apierrors.IsForbidden(err) && !apierrors.IsNotFound(err) {
		return err
	}
	if err := grantMemberLease(ctx, member); err != nil && !(exists && apierrors.IsNotFound(err)) {
		return err
	}
	if exists {
		return nil
	}
	// A rule just granted takes a moment to count.
	return wait.PollUntilContextTimeout(ctx, 250*time.Millisecond, 5*time.Second, true, func(ctx context.Context) (bool, error) {
		_, err := leases.Create(ctx, &coordinationv1.Lease{ObjectMeta: metav1.ObjectMeta{
			Name: clusterupgrade.LeaseName, Namespace: clusterupgrade.Namespace,
		}}, metav1.CreateOptions{})
		switch {
		case err == nil || apierrors.IsAlreadyExists(err):
			return true, nil
		case apierrors.IsForbidden(err) && ctx.Err() == nil:
			return false, nil
		default:
			return false, err
		}
	})
}

// grantMemberLease adds the lease rules to the release's Role of a member whose Role predates them in member-rbac.yaml
// (the identity may update its own Role by delegation). The member Job never grants itself access.
func grantMemberLease(ctx context.Context, member kubernetes.Interface) error {
	roles := member.RbacV1().Roles(clusterupgrade.Namespace)
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		role, err := roles.Get(ctx, releaseAccount, metav1.GetOptions{})
		if err != nil {
			return err
		}
		before := len(role.Rules)
		addMemberLeaseRules(role)
		if before == len(role.Rules) {
			return nil
		}
		_, err = roles.Update(ctx, role, metav1.UpdateOptions{})
		return err
	})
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

func addMemberLeaseRules(role *rbacv1.Role) {
	rules := []rbacv1.PolicyRule{
		{APIGroups: []string{"coordination.k8s.io"}, Resources: []string{"leases"}, ResourceNames: []string{clusterupgrade.LeaseName}, Verbs: []string{"get", "update"}},
		{APIGroups: []string{"coordination.k8s.io"}, Resources: []string{"leases"}, Verbs: []string{"create"}},
		{APIGroups: []string{"batch"}, Resources: []string{"jobs"}, Verbs: []string{"get"}},
	}
	for _, rule := range rules {
		granted := slices.ContainsFunc(role.Rules, func(current rbacv1.PolicyRule) bool {
			lacksVerb := slices.ContainsFunc(rule.Verbs, func(verb string) bool { return !slices.Contains(current.Verbs, verb) })
			return !lacksVerb && slices.Equal(current.APIGroups, rule.APIGroups) &&
				slices.Equal(current.Resources, rule.Resources) && slices.Equal(current.ResourceNames, rule.ResourceNames)
		})
		if !granted {
			role.Rules = append(role.Rules, rule)
		}
	}
}
