package imageupgrade

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade"
	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/nodeimage"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	ktesting "k8s.io/client-go/testing"
)

type fakeNodeImages struct {
	image, target, failImage string
	readErr                  func() error
}

func (f *fakeNodeImages) Read(context.Context) (nodeimage.NodeAgentTarget, error) {
	if f.readErr != nil {
		if err := f.readErr(); err != nil {
			return nodeimage.NodeAgentTarget{}, err
		}
	}
	return nodeimage.NodeAgentTarget{ClusterUID: "cluster-uid", Before: f.image}, nil
}
func (f *fakeNodeImages) Apply(_ context.Context, snapshot nodeimage.NodeAgentTarget) error {
	return f.write(snapshot, f.target)
}
func (f *fakeNodeImages) Restore(_ context.Context, snapshot nodeimage.NodeAgentTarget) error {
	return f.write(snapshot, snapshot.Before)
}
func (f *fakeNodeImages) write(snapshot nodeimage.NodeAgentTarget, next string) error {
	if snapshot.ClusterUID != "cluster-uid" || (f.image != snapshot.Before && f.image != f.target) {
		return clusterupgrade.ErrTargetChanged
	}
	f.image = next
	return nil
}
func (f *fakeNodeImages) WaitReady(_ context.Context, _ nodeimage.NodeAgentTarget, image string) error {
	if f.image != image {
		return clusterupgrade.ErrTargetChanged
	}
	if image == f.failImage {
		return errors.New("node rollout could not become ready")
	}
	return nil
}

func TestFirstUpgradeCanRollBackWithoutOldUpgradeState(t *testing.T) {
	old := clusterupgrade.Images{Agent: "previous-agent", Tools: "previous-tools"}
	target := clusterupgrade.Images{Agent: "broken-agent", Tools: "next-tools"}
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster-agent", Namespace: clusterupgrade.Namespace, UID: "agent-uid"},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "agent", Image: old.Agent, Args: []string{"--mode=cluster", "--image=" + old.Tools}}},
		}}},
		Status: appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1},
	}
	client := fake.NewClientset(deployment, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: CheckpointConfigMap, Namespace: clusterupgrade.Namespace},
	})
	client.PrependReactor("update", "deployments", func(action ktesting.Action) (bool, runtime.Object, error) {
		object := action.(ktesting.UpdateAction).GetObject().(*appsv1.Deployment)
		if object.Spec.Template.Spec.Containers[0].Image == target.Agent {
			object.Status.ReadyReplicas = 0
		} else {
			object.Status.ReadyReplicas = 1
		}
		return false, nil, nil
	})
	held := func(context.Context) error { return nil }
	store := ConfigMapCheckpoint{ConfigMaps: client.CoreV1().ConfigMaps(clusterupgrade.Namespace), JobUID: "job-one", CheckLease: held}
	nodes := &fakeNodeImages{image: "previous-node-agent", target: "next-node-agent"}
	executor := Executor{
		Deployments: client.AppsV1().Deployments(clusterupgrade.Namespace), ExpectedDeployment: "cluster-agent", NodeAgents: nodes, Checkpoints: store,
		HealthTimeout: 5 * time.Millisecond, CheckLease: held,
	}
	for i := 0; i < 2; i++ {
		if err := executor.Run(t.Context(), clusterupgrade.ImagePlan{Target: target, NodeImage: "next-node-agent"}, true); !errors.Is(err, clusterupgrade.ErrRolledBack) || clusterupgrade.Resumable(t.Context(), err) {
			t.Fatalf("attempt %d: %v", i, err)
		}
		got, err := executor.Deployments.Get(t.Context(), deployment.Name, metav1.GetOptions{})
		if err != nil || got.Spec.Template.Spec.Containers[0].Image != old.Agent || nodes.image != "previous-node-agent" {
			t.Fatalf("rollback did not restore original state: %v, node image %q", err, nodes.image)
		}
		checkpoint, err := store.Load(t.Context())
		if err != nil || checkpoint == nil || !checkpoint.RollingBack || checkpoint.Deployment.Before != old {
			t.Fatalf("rollback checkpoint lost: %v", err)
		}
	}
	store.JobUID = "job-without-rollback"
	executor.Checkpoints = store
	err := executor.Run(t.Context(), clusterupgrade.ImagePlan{Target: target, NodeImage: "next-node-agent"}, false)
	if !errors.Is(err, context.DeadlineExceeded) || clusterupgrade.Resumable(t.Context(), err) {
		t.Fatalf("a rollout that ran out of time was left to the next Pod: %v", err)
	}
}

func TestExecutorKeepsNodeAgentImageIndependent(t *testing.T) {
	target := clusterupgrade.Images{Agent: "cluster-target", Tools: "tools-target"}
	const nodeTarget = "node-target"
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster-agent", Namespace: clusterupgrade.Namespace, UID: "agent-uid"},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "agent", Image: "old-cluster", Args: []string{"--mode=cluster", "--image=old-tools"}}},
		}}},
		Status: appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1},
	}
	client := fake.NewClientset(deployment, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: CheckpointConfigMap, Namespace: clusterupgrade.Namespace},
	})
	checks := 0
	held := func(context.Context) error {
		checks++
		if checks == 3 {
			return apierrors.NewServiceUnavailable("member API restarting during readiness check")
		}
		return nil
	}
	store := ConfigMapCheckpoint{ConfigMaps: client.CoreV1().ConfigMaps(clusterupgrade.Namespace), JobUID: "job-two", CheckLease: held}
	nodes := &fakeNodeImages{image: "old-node", target: nodeTarget}
	executor := Executor{
		Deployments: client.AppsV1().Deployments(clusterupgrade.Namespace), ExpectedDeployment: "cluster-agent", NodeAgents: nodes, Checkpoints: store,
		HealthTimeout: 3 * time.Second, CheckLease: held,
	}
	if err := executor.Run(t.Context(), clusterupgrade.ImagePlan{Target: target, NodeImage: nodeTarget}, true); err != nil {
		t.Fatal(err)
	}
	state, err := store.Load(t.Context())
	if err != nil || state == nil || !state.Completed || state.Target != target || state.NodeImage != nodeTarget || nodes.image != nodeTarget {
		t.Fatalf("unexpected result: node image %q, checkpoint %+v, error %v", nodes.image, state, err)
	}
	if err := executor.Run(t.Context(), clusterupgrade.ImagePlan{Target: target, NodeImage: "another-node-target"}, true); err == nil {
		t.Fatal("a resumed job accepted a changed node image target")
	}
	// A new attempt whose node rollout fails restores its own baseline,
	// including the node image that differs from the cluster Agent image.
	store.JobUID = "job-three"
	executor.Checkpoints = store
	nodes.target, nodes.failImage = "broken-node", "broken-node"
	broken := clusterupgrade.Images{Agent: "different-cluster", Tools: "different-tools"}
	if err := executor.Run(t.Context(), clusterupgrade.ImagePlan{Target: broken, NodeImage: nodes.failImage}, true); !errors.Is(err, clusterupgrade.ErrRolledBack) {
		t.Fatalf("failed node rollout was not rolled back: %v", err)
	}
	live, err := executor.Deployments.Get(t.Context(), deployment.Name, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if live.Spec.Template.Spec.Containers[0].Image != target.Agent || nodes.image != nodeTarget {
		t.Fatalf("wrong rollback targets: cluster image %q, node image %q", live.Spec.Template.Spec.Containers[0].Image, nodes.image)
	}
}

// A read outside the rollout that the member API refuses once is made again; one it keeps refusing leaves the attempt
// to the Job's next Pod.
func TestExecutorReadsSurviveAnUnavailableAPI(t *testing.T) {
	for _, read := range []string{"get configmaps", "list deployments", "read node Agents", "get deployments"} {
		t.Run(read, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := fake.NewClientset(&appsv1.Deployment{
					ObjectMeta: metav1.ObjectMeta{Name: "cluster-agent", Namespace: clusterupgrade.Namespace, UID: "agent-uid"},
					Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: "agent", Image: "old-agent", Args: []string{"--mode=cluster", "--image=old-tools"}}},
					}}},
					Status: appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1},
				}, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: CheckpointConfigMap, Namespace: clusterupgrade.Namespace}})
				failures := 0
				refuse := func(called string) error {
					if called != read || failures == 0 {
						return nil
					}
					failures--
					return apierrors.NewServiceUnavailable("the member API is restarting")
				}
				client.PrependReactor("*", "*", func(action ktesting.Action) (bool, runtime.Object, error) {
					err := refuse(action.GetVerb() + " " + action.GetResource().Resource)
					return err != nil, nil, err
				})
				held := func(context.Context) error { return nil }
				executor := Executor{
					Deployments: client.AppsV1().Deployments(clusterupgrade.Namespace), ExpectedDeployment: "cluster-agent", HealthTimeout: time.Second,
					NodeAgents:  &fakeNodeImages{image: "old-node", target: "next-node", readErr: func() error { return refuse("read node Agents") }},
					Checkpoints: ConfigMapCheckpoint{ConfigMaps: client.CoreV1().ConfigMaps(clusterupgrade.Namespace), JobUID: "attempt", CheckLease: held},
					CheckLease:  held,
				}
				run := func() error {
					return executor.Run(t.Context(), clusterupgrade.ImagePlan{Target: clusterupgrade.Images{Agent: "next-agent", Tools: "next-tools"}, NodeImage: "next-node"}, true)
				}
				if read == "get deployments" {
					// Only a completed upgrade reads its Deployment outside the rollout.
					if err := run(); err != nil {
						t.Fatal(err)
					}
				}
				failures = 1000
				if err := run(); !clusterupgrade.Resumable(t.Context(), err) {
					t.Fatalf("a lasting outage must leave the attempt to the next Pod: %v", err)
				}
				failures = 1
				if err := run(); err != nil || failures != 0 {
					t.Fatalf("one refused read ended the upgrade: %v", err)
				}
			})
		})
	}
}

func TestCompletionReceiptSurvivesAnUnavailableOrLostUpdate(t *testing.T) {
	for _, lostResponse := range []bool{false, true} {
		name := "persistent unavailable"
		if lostResponse {
			name = "update committed with lost response"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				old := clusterupgrade.Images{Agent: "old-agent", Tools: "old-tools"}
				target := clusterupgrade.Images{Agent: "next-agent", Tools: "next-tools"}
				deployment := &appsv1.Deployment{
					ObjectMeta: metav1.ObjectMeta{Name: "cluster-agent", Namespace: clusterupgrade.Namespace, UID: "agent-uid"},
					Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: "agent", Image: old.Agent, Args: []string{"--mode=cluster", "--image=" + old.Tools}}},
					}}},
					Status: appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1},
				}
				client := fake.NewClientset(deployment, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: CheckpointConfigMap, Namespace: clusterupgrade.Namespace}})
				cmGVR := corev1.SchemeGroupVersion.WithResource("configmaps")
				outage, completionWrites := true, 0
				client.PrependReactor("update", "configmaps", func(action ktesting.Action) (bool, runtime.Object, error) {
					next := action.(ktesting.UpdateAction).GetObject().(*corev1.ConfigMap)
					checkpoint, err := ReadCheckpoint(next, "attempt")
					if err != nil {
						return true, nil, err
					}
					if checkpoint == nil || !checkpoint.Completed {
						return false, nil, nil
					}
					completionWrites++
					if !outage {
						return false, nil, nil
					}
					if lostResponse {
						if err := client.Tracker().Update(cmGVR, next, clusterupgrade.Namespace); err != nil {
							return true, nil, err
						}
					}
					return true, nil, apierrors.NewServiceUnavailable("completion update response unavailable")
				})
				held := func(context.Context) error { return nil }
				store := ConfigMapCheckpoint{ConfigMaps: client.CoreV1().ConfigMaps(clusterupgrade.Namespace), JobUID: "attempt", CheckLease: held}
				nodes := &fakeNodeImages{image: "old-node", target: "next-node"}
				executor := Executor{
					Deployments: client.AppsV1().Deployments(clusterupgrade.Namespace), ExpectedDeployment: "cluster-agent", NodeAgents: nodes,
					Checkpoints: store, HealthTimeout: time.Second, CheckLease: held,
				}
				err := executor.Run(ctx, clusterupgrade.ImagePlan{Target: target, NodeImage: "next-node"}, true)
				if lostResponse {
					if err != nil || completionWrites != 1 {
						t.Fatalf("already persisted completion was written again: %d writes, %v", completionWrites, err)
					}
				} else {
					if !clusterupgrade.Resumable(ctx, err) || !apierrors.IsServiceUnavailable(err) || completionWrites < 2 {
						t.Fatalf("completion outage was not retryable: %d writes, %v", completionWrites, err)
					}
					saved, err := store.Load(ctx)
					if err != nil || saved == nil || saved.Completed || saved.RollingBack || saved.Deployment.Before != old {
						t.Fatalf("original checkpoint changed during the outage: %+v, %v", saved, err)
					}
					outage = false
					client.ClearActions()
					if err := executor.Run(ctx, clusterupgrade.ImagePlan{Target: target, NodeImage: "next-node"}, true); err != nil {
						t.Fatalf("replacement executor did not finish the original attempt: %v", err)
					}
					for _, action := range client.Actions() {
						if action.Matches("update", "deployments") {
							t.Fatal("replacement rewrote the already applied Deployment")
						}
					}
				}
				saved, err := store.Load(ctx)
				if err != nil || saved == nil || !saved.Completed || saved.RollingBack || saved.Deployment.Before != old || nodes.image != "next-node" {
					t.Fatalf("completion lost the original baseline: %+v, image=%s, %v", saved, nodes.image, err)
				}
			})
		})
	}
}
