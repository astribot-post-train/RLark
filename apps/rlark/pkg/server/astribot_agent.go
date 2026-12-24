package server

import (
	"context"
	"fmt"

	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/leaderelection"
)

// grantOwnClusterReader lets the agent read its own Cluster and no other: the cluster Agent keeps its cluster's
// node Agent DaemonSet as spec.nodeAgents declares it. Cluster is cluster-scoped, so the grant names it (in its
// canonical form the Cluster is named as the agent's namespace).
func (s *Server) grantOwnClusterReader(ctx context.Context, agentID, namespace, saName string) error {
	readerName := fmt.Sprintf("%s-cluster-%s", saName, agentID)
	reader := &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: readerName},
		Rules: []rbacv1.PolicyRule{
			{APIGroups: []string{"rlinf.io"}, Resources: []string{"clusters"}, ResourceNames: []string{namespace}, Verbs: []string{"get", "list", "watch"}},
		},
	}
	if err := updateOrCreate(ctx, s.kubeClient.RbacV1().ClusterRoles(), "ClusterRole", reader); err != nil {
		return err
	}
	readerBinding := &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: readerName},
		Subjects:   []rbacv1.Subject{{Kind: "ServiceAccount", Name: saName, Namespace: namespace}},
		RoleRef:    rbacv1.RoleRef{Kind: "ClusterRole", Name: readerName, APIGroup: "rbac.authorization.k8s.io"},
	}
	return updateOrCreate(ctx, s.kubeClient.RbacV1().ClusterRoleBindings(), "ClusterRoleBinding", readerBinding)
}

// updateOrCreate writes object over the one of its name, or creates it where there is none. One created meanwhile, by
// another connection of the same agent, is as good.
func updateOrCreate[T metav1.Object](ctx context.Context, objects interface {
	Update(context.Context, T, metav1.UpdateOptions) (T, error)
	Create(context.Context, T, metav1.CreateOptions) (T, error)
}, kind string, object T) error {
	_, err := objects.Update(ctx, object, metav1.UpdateOptions{})
	if err == nil {
		return nil
	}
	if !errors.IsNotFound(err) {
		return fmt.Errorf("update %s %s: %w", kind, object.GetName(), err)
	}
	if _, err := objects.Create(ctx, object, metav1.CreateOptions{}); err != nil && !errors.IsAlreadyExists(err) {
		return fmt.Errorf("create %s %s: %w", kind, object.GetName(), err)
	}
	return nil
}

// keepLeading runs le until ctx ends. Run returns when a renewal misses RenewDeadline (the management API
// stalled): the lease is taken again, where the official code gave it up for good (an agent's node stayed Offline
// until the agent reconnected; the server stopped broadcasting).
func keepLeading(ctx context.Context, le *leaderelection.LeaderElector) {
	for ctx.Err() == nil {
		le.Run(ctx)
	}
}
