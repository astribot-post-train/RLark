package nodeimage

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/batchplan"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/memberlease"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
	"github.com/rlinf/rlark/apps/rlark/pkg/apis"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	authv1 "k8s.io/api/authentication/v1"
	authorizationv1 "k8s.io/api/authorization/v1"
	batchv1 "k8s.io/api/batch/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
	"k8s.io/utils/ptr"
	runtimeclient "sigs.k8s.io/controller-runtime/pkg/client"
	runtimefake "sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const brokerDigest = "@sha256:1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef"

func TestNodeImageBrokerScopesWritesAndRejectsForwardReplay(t *testing.T) {
	ctx := t.Context()
	id := memberlease.ExecutorIdentity{ChildUID: "attempt", ChildName: "batch-lab", PodName: "executor", PodUID: "executor-pod"}
	grant := imageGrant{
		DaemonSetUID: "ds-uid", ChildUID: types.UID(id.ChildUID),
		Baseline: NodeAgentTarget{ClusterUID: "lab-uid", Before: "registry.example/node-old" + brokerDigest},
		Plan: clusterupgrade.ImagePlan{
			Target:    clusterupgrade.Images{Agent: "registry.example/agent" + brokerDigest, Tools: "registry.example/tools" + brokerDigest},
			NodeImage: "registry.example/node-new" + brokerDigest,
		},
		ExecutorImage: "registry.example/upgrade" + brokerDigest, Expires: time.Now().Add(time.Hour), Phase: grantApproved,
	}
	data, err := json.Marshal(grant)
	require.NoError(t, err)
	cluster := &rlark.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: "lab", UID: types.UID(grant.Baseline.ClusterUID),
			Annotations: map[string]string{clusterupgrade.DriverAnnotation: clusterupgrade.DriverImageOnly, grantAnnotation: string(data), "unrelated": "preserve"}},
		Spec: rlark.ClusterSpec{NodeAgents: &rlark.ClusterNodeAgents{Enabled: true, Image: grant.Baseline.Before, NodeSelector: map[string]string{"robot": "true"}}},
	}
	other := cluster.DeepCopy()
	other.Name, other.UID = "other", "other-uid"
	scheme := runtime.NewScheme()
	require.NoError(t, rlark.AddToScheme(scheme))
	clusters := runtimefake.NewClientBuilder().WithScheme(scheme).WithObjects(cluster, other).Build()
	readCluster := func() *rlark.Cluster {
		current := &rlark.Cluster{}
		require.NoError(t, clusters.Get(ctx, runtimeclient.ObjectKey{Name: "lab"}, current))
		return current
	}
	job := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: apis.Namespace, Name: memberlease.JobName(id.ChildUID), UID: "local-job", Labels: map[string]string{memberlease.ChildUIDLabel: id.ChildUID}}}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: apis.Namespace, Name: id.PodName, UID: types.UID(id.PodUID),
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(job, batchv1.SchemeGroupVersion.WithKind("Job"))}},
		Spec:   corev1.PodSpec{ServiceAccountName: memberlease.JobServiceAccount, Containers: []corev1.Container{{Name: "upgrade", Image: grant.ExecutorImage}}},
		Status: corev1.PodStatus{Phase: corev1.PodPending},
	}
	now := metav1.NewMicroTime(time.Now())
	lease := &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{Name: memberlease.LeaseName, Namespace: apis.Namespace, Annotations: map[string]string{"rlark.io/upgrade-executor": id.PodName + "/" + id.PodUID + "/" + string(job.UID)}},
		Spec:       coordinationv1.LeaseSpec{HolderIdentity: ptr.To("upgrade-job/" + id.ChildUID), RenewTime: &now, LeaseDurationSeconds: ptr.To(int32(300))},
	}
	ds := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Namespace: apis.Namespace, Name: nodeagent.Name, UID: grant.DaemonSetUID, Generation: 2,
			Labels: map[string]string{nodeagent.ManagedByLabel: nodeagent.ManagedBy}},
		Spec: appsv1.DaemonSetSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: nodeagent.Name, Image: grant.Baseline.Before}},
		}}},
		Status: appsv1.DaemonSetStatus{ObservedGeneration: 2, DesiredNumberScheduled: 2, UpdatedNumberScheduled: 1, NumberAvailable: 2},
	}
	member := fake.NewClientset(job, pod, lease, ds)
	member.PrependReactor("create", "tokenreviews", func(action ktesting.Action) (bool, runtime.Object, error) {
		review := action.(ktesting.CreateAction).GetObject().(*authv1.TokenReview)
		require.Equal(t, []string{memberlease.BrokerAudience}, review.Spec.Audiences)
		review.Status = authv1.TokenReviewStatus{
			Authenticated: review.Spec.Token == "bound-token" || review.Spec.Token == "unbound-token",
			Audiences:     []string{memberlease.BrokerAudience},
			User:          authv1.UserInfo{Username: "system:serviceaccount:" + apis.Namespace + ":" + memberlease.JobServiceAccount},
		}
		if review.Spec.Token == "bound-token" {
			review.Status.User.Extra = map[string]authv1.ExtraValue{
				"authentication.kubernetes.io/pod-name": {id.PodName}, "authentication.kubernetes.io/pod-uid": {id.PodUID},
			}
		}
		return true, review, nil
	})
	inventory := brokerMemberConfig{ClusterUID: cluster.UID, ExecutorImage: grant.ExecutorImage}
	served := broker{management: clusters, members: map[string]brokerMember{
		"lab":   {brokerMemberConfig: inventory, client: member},
		"other": {brokerMemberConfig: brokerMemberConfig{ClusterUID: other.UID}, client: fake.NewClientset()},
	}}
	enrolledBefore := broker{management: clusters, members: map[string]brokerMember{"lab": {
		brokerMemberConfig: brokerMemberConfig{ClusterUID: "recreated", ExecutorImage: grant.ExecutorImage}, client: member,
	}}}
	_, err = enrolledBefore.Execute(ctx, imageRequest{Cluster: "lab", Executor: id, Action: readImage, Plan: grant.Plan}, "bound-token")
	require.ErrorIs(t, err, errNoGrant)
	server := httptest.NewTLSServer(served)
	t.Cleanup(server.Close)
	origin, err := url.Parse(server.URL)
	require.NoError(t, err)
	trust := clusterupgrade.BrokerTrust{Origin: origin, Roots: x509.NewCertPool()}
	trust.Roots.AddCert(server.Certificate())
	newClient := func(cluster, token string) *Client {
		client := NewClient(trust, cluster, id, grant.Plan,
			func(context.Context) error { return nil })
		client.token = func() (string, error) { return token, nil }
		return client
	}

	_, err = newClient("other", "bound-token").Read(ctx)
	require.ErrorIs(t, err, errNoGrant)
	_, err = newClient("lab", "unbound-token").Read(ctx)
	require.ErrorIs(t, err, memberlease.ErrUnverifiedExecutor)

	client := newClient("lab", "bound-token")
	snap, err := client.Read(ctx)
	require.NoError(t, err)
	require.Equal(t, grant.Baseline, snap)
	unapproved := newClient("lab", "bound-token")
	unapproved.request.Plan.NodeImage = "unapproved"
	require.ErrorIs(t, unapproved.Apply(ctx, snap), errNoGrant)
	require.Equal(t, grant.Baseline.Before, readCluster().Spec.NodeAgents.Image)
	fenced := newClient("lab", "bound-token")
	fenced.checkLease = func(context.Context) error { return memberlease.ErrLeaseLost }
	require.ErrorIs(t, fenced.Apply(ctx, snap), memberlease.ErrLeaseLost)
	require.Equal(t, grant.Baseline.Before, readCluster().Spec.NodeAgents.Image)
	replaced := NodeAgentTarget{ClusterUID: snap.ClusterUID, Before: "another baseline"}
	require.ErrorIs(t, client.Apply(ctx, replaced), errNoGrant)
	require.Equal(t, grant.Baseline.Before, readCluster().Spec.NodeAgents.Image)
	require.NoError(t, client.Apply(ctx, snap))
	require.NoError(t, client.Apply(ctx, snap))

	observed, err := client.call(ctx, observeRollout, &snap)
	require.NoError(t, err)
	require.False(t, observed.Ready, "an incomplete rollout cannot be certified")
	ds.Spec.Template.Spec.Containers[0].Image = grant.Plan.NodeImage
	_, err = member.AppsV1().DaemonSets(apis.Namespace).Update(ctx, ds, metav1.UpdateOptions{})
	require.NoError(t, err)
	ds.Status.UpdatedNumberScheduled = ds.Status.DesiredNumberScheduled
	_, err = member.AppsV1().DaemonSets(apis.Namespace).UpdateStatus(ctx, ds, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.NoError(t, client.WaitReady(ctx, snap, grant.Plan.NodeImage))

	require.NoError(t, client.Restore(ctx, snap))
	require.ErrorIs(t, client.Apply(ctx, snap), errNoGrant)
	current := readCluster()
	require.Equal(t, cluster.Spec, current.Spec, "rollback preserves Cluster fields")
	require.Equal(t, "preserve", current.Annotations["unrelated"])
	replayGrant, err := readGrant(current, grant.ChildUID)
	require.NoError(t, err)
	require.Equal(t, grantRolledBack, replayGrant.Phase)

	lease.Spec.HolderIdentity = ptr.To("another-attempt")
	_, err = member.CoordinationV1().Leases(apis.Namespace).Update(ctx, lease, metav1.UpdateOptions{})
	require.NoError(t, err)
	_, err = client.call(ctx, readImage, &snap)
	require.ErrorIs(t, err, clusterupgrade.ErrTargetChanged)

	// Exercise automatic issuance with the same live verifier fixture and
	// a management child whose spec must agree with the owned parent.
	lease.Spec.HolderIdentity = ptr.To("upgrade-job/" + id.ChildUID)
	_, err = member.CoordinationV1().Leases(apis.Namespace).Update(ctx, lease, metav1.UpdateOptions{})
	require.NoError(t, err)
	current = readCluster()
	delete(current.Annotations, grantAnnotation)
	current.Annotations[batchplan.ManagedBatchAnnotation] = "enabled"
	current.Spec.AgentNamespace = "lab"
	require.NoError(t, clusters.Update(ctx, current))
	ds.Spec.Template.Spec.Containers[0].Image = grant.Baseline.Before
	_, err = member.AppsV1().DaemonSets(apis.Namespace).Update(ctx, ds, metav1.UpdateOptions{})
	require.NoError(t, err)
	deployConfig := "apiVersion: rlark.io/v1alpha1\nkind: DeployConfig\nplane: data\nkubernetes:\n  agent-image: " +
		grant.Plan.Target.Agent + "\n  image: " + grant.Plan.Target.Tools + "\n  node-agent-image: " + grant.Plan.NodeImage + "\n"
	parent := &rlark.UpgradeJob{
		ObjectMeta: metav1.ObjectMeta{Name: "batch", UID: "real-parent"},
		Spec: rlark.UpgradeJobSpec{Image: "stock-upgrader", ClusterNames: []string{"lab"},
			ConfigPatch: "apiVersion: astribot.rlark.io/v1alpha1\nkind: BatchDeployConfig\nmanaged:\n  executorImage: " + grant.ExecutorImage +
				"\n  deployConfig: |\n    " + strings.ReplaceAll(strings.TrimSuffix(deployConfig, "\n"), "\n", "\n    ") + "\n",
			Strategy: rlark.UpgradeStrategy{TimeoutSeconds: 120, AutoRollback: true}},
	}
	child := &rlark.ClusterUpgradeJob{
		ObjectMeta: metav1.ObjectMeta{Name: id.ChildName, Namespace: "lab", UID: types.UID(id.ChildUID),
			Annotations:     map[string]string{batchplan.ChildClusterUIDAnnotation: grant.Baseline.ClusterUID},
			Labels:          map[string]string{"rlark.io/cluster": "lab"},
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(parent, rlark.GroupVersion.WithKind("UpgradeJob"))}},
		Spec: rlark.ClusterUpgradeJobSpec{UpgradeJobName: parent.Name, Image: grant.ExecutorImage, ConfigPatch: deployConfig + "# edited child\n", TimeoutSeconds: 120, AutoRollback: true},
	}
	require.NoError(t, clusters.Create(ctx, parent))
	require.NoError(t, clusters.Create(ctx, child))
	authorizer, memberMayWrite := fake.NewClientset(), true
	authorizer.PrependReactor("create", "subjectaccessreviews", func(action ktesting.Action) (bool, runtime.Object, error) {
		review := action.(ktesting.CreateAction).GetObject().(*authorizationv1.SubjectAccessReview)
		attributes := *review.Spec.ResourceAttributes
		if attributes.Verb == "update" {
			checked := map[string]string{"clusterupgradejobs": "lab/" + child.Name, "upgradejobs": "/" + parent.Name, "clusters": "/lab"}
			require.Equal(t, checked[attributes.Resource], attributes.Namespace+"/"+attributes.Name)
		}
		review.Status.Allowed = memberMayWrite
		return true, review, nil
	})
	served.authorizer = authorizer
	read := imageRequest{Cluster: "lab", Executor: id, Action: readImage, Plan: grant.Plan}
	_, err = served.Execute(ctx, read, "bound-token")
	require.ErrorIs(t, err, clusterupgrade.ErrBatchAuthority)
	memberMayWrite = false
	_, err = served.Execute(ctx, read, "bound-token")
	require.ErrorIs(t, err, errNoGrant, "member cannot change the approved child spec")
	require.NoError(t, clusters.Get(ctx, runtimeclient.ObjectKeyFromObject(child), child))
	child.Spec.ConfigPatch = deployConfig
	require.NoError(t, clusters.Update(ctx, child))

	result, err := served.Execute(ctx, read, "bound-token")
	require.NoError(t, err)
	require.Equal(t, grantApproved, result.Phase)
	require.Equal(t, snap, result.Baseline)
	record, err := readGrant(readCluster(), grant.ChildUID)
	require.NoError(t, err)
	require.True(t, time.Now().Before(record.Expires))
	require.Equal(t, grant.DaemonSetUID, record.DaemonSetUID)
	require.Equal(t, grant.Plan.NodeImage, record.Plan.NodeImage)

	// An operator removes the grant during the attempt: its next write needs the same baseline.
	current = readCluster()
	delete(current.Annotations, grantAnnotation)
	require.NoError(t, clusters.Update(ctx, current))
	apply := imageRequest{Cluster: "lab", Executor: id, Action: applyImage, Plan: grant.Plan, Recorded: &replaced}
	_, err = served.Execute(ctx, apply, "bound-token")
	require.ErrorIs(t, err, errNoGrant)
	require.Empty(t, readCluster().Annotations[grantAnnotation])
	apply.Recorded = &snap
	_, err = served.Execute(ctx, apply, "bound-token")
	require.NoError(t, err)
	record, err = readGrant(readCluster(), grant.ChildUID)
	require.NoError(t, err)
	require.Equal(t, grantApplied, record.Phase)
}

func TestVerifyManagedCompletionRequiresAppliedAttemptAndSameReadyDaemonSet(t *testing.T) {
	images := clusterupgrade.Images{Agent: "registry.example/agent" + brokerDigest, Tools: "registry.example/tools" + brokerDigest}
	grant := imageGrant{DaemonSetUID: "daemonset", ChildUID: "child",
		Baseline:      NodeAgentTarget{ClusterUID: "cluster", Before: "registry.example/old" + brokerDigest},
		Plan:          clusterupgrade.ImagePlan{Target: images, NodeImage: "registry.example/node" + brokerDigest},
		ExecutorImage: "registry.example/upgrade" + brokerDigest, Expires: time.Now().Add(-time.Hour), Phase: grantApplied}
	encoded, err := json.Marshal(grant)
	require.NoError(t, err)
	cluster := &rlark.Cluster{
		ObjectMeta: metav1.ObjectMeta{Name: "lab", UID: types.UID(grant.Baseline.ClusterUID), ResourceVersion: "19",
			Annotations: map[string]string{clusterupgrade.DriverAnnotation: clusterupgrade.DriverImageOnly, grantAnnotation: string(encoded)}},
		Spec: rlark.ClusterSpec{NodeAgents: &rlark.ClusterNodeAgents{Enabled: true, Image: grant.Plan.NodeImage}},
	}
	daemon := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{UID: grant.DaemonSetUID, Generation: 3, Labels: map[string]string{nodeagent.ManagedByLabel: nodeagent.ManagedBy}},
		Spec: appsv1.DaemonSetSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{
			{Name: nodeagent.Name, Image: grant.Plan.NodeImage},
		}}}},
		Status: appsv1.DaemonSetStatus{ObservedGeneration: 3, DesiredNumberScheduled: 1, UpdatedNumberScheduled: 1, NumberAvailable: 1},
	}
	job := &rlark.ClusterUpgradeJob{ObjectMeta: metav1.ObjectMeta{UID: grant.ChildUID},
		Spec: rlark.ClusterUpgradeJobSpec{Image: grant.ExecutorImage, ConfigPatch: "apiVersion: rlark.io/v1alpha1\nkind: DeployConfig\nplane: data\nkubernetes:\n  agent-image: " +
			images.Agent + "\n  image: " + images.Tools + "\n  node-agent-image: " + grant.Plan.NodeImage + "\n"}}
	plan := grant.Plan
	baseline := grant.Baseline
	require.True(t, VerifyCompletion(cluster, daemon, job, plan, baseline), "expired grant should still provide read-only evidence")
	replaced := daemon.DeepCopy()
	replaced.UID = "replacement"
	require.False(t, VerifyCompletion(cluster, replaced, job, plan, baseline))
	stale := daemon.DeepCopy()
	stale.Status.ObservedGeneration--
	require.False(t, VerifyCompletion(cluster, stale, job, plan, baseline))
	modified := cluster.DeepCopy()
	modified.Spec.NodeAgents.Image = grant.Baseline.Before
	require.False(t, VerifyCompletion(modified, daemon, job, plan, baseline))
	newAttempt := job.DeepCopy()
	newAttempt.UID = "different-attempt"
	require.False(t, VerifyCompletion(cluster, daemon, newAttempt, plan, baseline))
}

func TestDegradedNodeRolloutRequiresReadyNodesAtIntendedImage(t *testing.T) {
	const old, target = "before", "after"
	ds := &appsv1.DaemonSet{
		ObjectMeta: metav1.ObjectMeta{Name: nodeagent.Name, Namespace: apis.Namespace, UID: "original", Generation: 2},
		Spec: appsv1.DaemonSetSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "fixture"}},
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: nodeagent.Name, Image: target}}}}},
		Status: appsv1.DaemonSetStatus{ObservedGeneration: 2, DesiredNumberScheduled: 2, UpdatedNumberScheduled: 1, NumberAvailable: 1},
	}
	node := func(name string, status corev1.ConditionStatus) *corev1.Node {
		return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Status: corev1.NodeStatus{
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: status}},
		}}
	}
	pod := func(name, image string, status corev1.ConditionStatus) *corev1.Pod {
		return &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: apis.Namespace, Labels: map[string]string{"app": "fixture"},
				OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(ds, appsv1.SchemeGroupVersion.WithKind("DaemonSet"))}},
			Spec:   corev1.PodSpec{NodeName: name, Containers: []corev1.Container{{Name: nodeagent.Name, Image: image}}},
			Status: corev1.PodStatus{Phase: corev1.PodRunning, Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: status}}},
		}
	}
	ctx := t.Context()
	grant := imageGrant{Baseline: NodeAgentTarget{Before: old}, Plan: clusterupgrade.ImagePlan{NodeImage: target}, Phase: grantApplied}
	online, offline := node("online", corev1.ConditionTrue), node("offline", corev1.ConditionUnknown)
	updated, stale := pod("online", target, corev1.ConditionTrue), pod("offline", old, corev1.ConditionFalse)
	member := fake.NewClientset(online, offline, updated, stale)
	ok, err := observeAvailableNodeAgents(ctx, member, ds, declaredImage(grant))
	require.NoError(t, err)
	require.True(t, ok, "confirmed offline node can be deferred")

	offline.Status.Conditions[0].Status = corev1.ConditionTrue
	_, err = member.CoreV1().Nodes().UpdateStatus(ctx, offline, metav1.UpdateOptions{})
	require.NoError(t, err)
	ok, err = observeAvailableNodeAgents(ctx, member, ds, declaredImage(grant))
	require.NoError(t, err)
	require.False(t, ok, "a returning node must run the target image")

	updated.Spec.Containers[0].Image = old
	ds.Spec.Template.Spec.Containers[0].Image = old
	grant.Phase = grantRolledBack
	_, err = member.CoreV1().Pods(apis.Namespace).Update(ctx, updated, metav1.UpdateOptions{})
	require.NoError(t, err)
	offline.Status.Conditions[0].Status = corev1.ConditionFalse
	_, err = member.CoreV1().Nodes().UpdateStatus(ctx, offline, metav1.UpdateOptions{})
	require.NoError(t, err)
	ok, err = observeAvailableNodeAgents(ctx, member, ds, declaredImage(grant))
	require.NoError(t, err)
	require.True(t, ok, "rollback verifies the restored online node while the other is offline")
	require.NoError(t, member.CoreV1().Pods(apis.Namespace).Delete(ctx, stale.Name, metav1.DeleteOptions{}))
	ok, err = observeAvailableNodeAgents(ctx, member, ds, declaredImage(grant))
	require.NoError(t, err)
	require.False(t, ok, "missing Pods do not prove offline targets")
}

func TestDamagedGrantBlocksIssuing(t *testing.T) {
	readable, err := json.Marshal(imageGrant{ChildUID: "before", Expires: time.Now().Add(-time.Minute)})
	require.NoError(t, err)
	for _, test := range []struct {
		name, grant, child string
		want               bool
	}{
		{"no grant", "", "next", true},
		{"another attempt", string(readable), "next", true},
		{"same attempt", string(readable), "before", false},
		{"damaged", "damaged", "next", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			cluster := &rlark.Cluster{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{grantAnnotation: test.grant}}}
			_, err := readGrant(cluster, types.UID(test.child))
			require.ErrorIs(t, err, errNoGrant)
			require.Equal(t, test.want, errors.Is(err, errGrantMissing))
		})
	}
}
