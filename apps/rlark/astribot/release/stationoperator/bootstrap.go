// Package stationoperator prepares and verifies the station operator's identities in the member clusters: the policy that
// binds them, their credentials in the management plane, and the scope of members they work in.
package stationoperator

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/release"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

const accountNamespace = "station-operator"
const policyName = "station-operator-node-intents"

// BootstrapManagement writes the operator's accounts and permissions of the management plane.
func BootstrapManagement(ctx context.Context, management dynamic.Interface, tree release.Tree) error {
	const file = "station-operator-management"
	if err := requireFiles(tree, file); err != nil {
		return err
	}
	return applyFile(ctx, management, tree, file, "management")
}

// requireFiles refuses a tree without one of the files before anything of it is written: an absent file states no
// objects, and applying it would pass as done.
func requireFiles(tree release.Tree, files ...string) error {
	for _, file := range files {
		if tree.Files[file] == "" {
			return fmt.Errorf("the release archive must contain %s", file)
		}
	}
	return nil
}

func applyFile(ctx context.Context, client dynamic.Interface, tree release.Tree, file, location string) error {
	definitions, err := release.ParseDefinitions(file, []byte(tree.Files[file]))
	if err != nil {
		return err
	}
	return release.ApplyDefinitions(ctx, client, definitions, location, nil)
}

// BootstrapMember prepares policy before issuing any writer
// credential. The existing release credential identifies the expected cluster.
func BootstrapMember(ctx context.Context, inventory dynamic.Interface, management kubernetes.Interface, cluster string, admin *rest.Config, tree release.Tree) error {
	trusted, err := verifyMemberIdentity(ctx, inventory, management, cluster, admin)
	if err != nil {
		return err
	}
	if err := requireFiles(tree, "station-operator-member", "station-operator-admission", "station-operator-writer"); err != nil {
		return err
	}
	member, err := kubernetes.NewForConfig(admin)
	if err != nil {
		return err
	}
	if err := applyPolicy(ctx, member, admin, cluster, tree); err != nil {
		return err
	}
	for _, role := range roles {
		if err := publishCredential(ctx, member, management, trusted, cluster, role); err != nil {
			return fmt.Errorf("cluster %s %s identity: %w", cluster, role, err)
		}
	}
	return nil
}

// verifyMemberIdentity checks that admin reaches the cluster the release's own credential for it does, an active
// registered member, and returns that credential's config.
func verifyMemberIdentity(ctx context.Context, inventory dynamic.Interface, management kubernetes.Interface, cluster string, admin *rest.Config) (*rest.Config, error) {
	registered, err := release.ReadCluster(ctx, inventory, cluster)
	if err != nil {
		return nil, err
	}
	if registered.Spec.Delisted || registered.DeletionTimestamp != nil {
		return nil, errors.New("station operator credentials require an active registered member")
	}
	reg, err := management.CoreV1().Secrets(release.CredentialNamespace).Get(ctx, release.CredentialName(cluster), metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	if reg.Labels[release.ClusterLabel] != cluster {
		return nil, errors.New("member release credential ownership does not match the requested cluster")
	}
	trusted, err := clientcmd.RESTConfigFromKubeConfig(reg.Data[release.CredentialKey])
	if err != nil {
		return nil, err
	}
	if !verifiesServer(trusted) {
		return nil, errors.New("registered member credential requires HTTPS with an explicit CA")
	}
	var uids []types.UID
	for _, config := range []*rest.Config{trusted, admin} {
		client, err := kubernetes.NewForConfig(config)
		if err != nil {
			return nil, err
		}
		namespace, err := client.CoreV1().Namespaces().Get(ctx, "kube-system", metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		uids = append(uids, namespace.UID)
	}
	if uids[0] != uids[1] {
		return nil, errors.New("administrator kubeconfig is for a different member cluster")
	}
	return trusted, nil
}

// verifiesServer: the config reaches a member over HTTPS and verifies it by the CA it states.
func verifiesServer(config *rest.Config) bool {
	return !config.Insecure && strings.HasPrefix(config.Host, "https://") && len(config.CAData) != 0
}

// applyPolicy writes the member RBAC and admission policy, and grants the writer only once the policy is
// type-checked and a dry run as the writer shows it enforced.
func applyPolicy(ctx context.Context, member kubernetes.Interface, admin *rest.Config, cluster string, tree release.Tree) error {
	definitions, err := dynamic.NewForConfig(admin)
	if err != nil {
		return err
	}
	for _, file := range []string{"station-operator-member", "station-operator-admission"} {
		if err := applyFile(ctx, definitions, tree, file, cluster); err != nil {
			return err
		}
	}
	if err := waitForPolicyTypeCheck(ctx, member); err != nil {
		return fmt.Errorf("cluster %s: station writer grant requires a type-checked policy: %w", cluster, err)
	}
	if err := applyFile(ctx, definitions, tree, "station-operator-writer", cluster); err != nil {
		return err
	}
	writer := rest.CopyConfig(admin)
	writer.Impersonate = rest.ImpersonationConfig{
		UserName: "system:serviceaccount:" + accountNamespace + ":writer",
		Groups:   []string{"system:serviceaccounts", "system:serviceaccounts:" + accountNamespace, "system:authenticated"},
	}
	probe, err := kubernetes.NewForConfig(writer)
	if err != nil {
		return err
	}
	var verifyErr error
	if err := wait.PollUntilContextTimeout(ctx, 400*time.Millisecond, 12*time.Second, true, func(ctx context.Context) (bool, error) {
		verifyErr = verifyWriter(ctx, probe)
		return verifyErr == nil, nil
	}); err != nil {
		return fmt.Errorf("cluster %s: credentials were not published: %w", cluster, errors.Join(err, verifyErr))
	}
	return nil
}

// waitForPolicyTypeCheck waits until the member's API server has type-checked the policy as it is, without a warning.
func waitForPolicyTypeCheck(ctx context.Context, member kubernetes.Interface) error {
	return wait.PollUntilContextTimeout(ctx, 400*time.Millisecond, 15*time.Second, true, func(ctx context.Context) (bool, error) {
		policy, err := member.AdmissionregistrationV1().ValidatingAdmissionPolicies().Get(ctx, policyName, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		if policy.Status.TypeChecking == nil || policy.Status.ObservedGeneration != policy.Generation {
			return false, nil
		}
		if len(policy.Status.TypeChecking.ExpressionWarnings) != 0 {
			return false, fmt.Errorf("station writer policy type checking reported warnings: %v", policy.Status.TypeChecking.ExpressionWarnings)
		}
		return true, nil
	})
}
