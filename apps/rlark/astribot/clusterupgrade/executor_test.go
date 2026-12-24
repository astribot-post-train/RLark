package clusterupgrade

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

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

func (f *fakeNodeImages) Read(context.Context) (NodeAgentTarget, error) {
	if f.readErr != nil {
		if err := f.readErr(); err != nil {
			return NodeAgentTarget{}, err
		}
	}
	return NodeAgentTarget{ClusterUID: "cluster-uid", Before: f.image}, nil
}
func (f *fakeNodeImages) Apply(_ context.Context, snapshot NodeAgentTarget) error {
	return f.write(snapshot, f.target)
}
func (f *fakeNodeImages) Restore(_ context.Context, snapshot NodeAgentTarget) error {
	return f.write(snapshot, snapshot.Before)
}
func (f *fakeNodeImages) write(snapshot NodeAgentTarget, next string) error {
	if snapshot.ClusterUID != "cluster-uid" || (f.image != snapshot.Before && f.image != f.target) {
		return ErrTargetChanged
	}
	f.image = next
	return nil
}
func (f *fakeNodeImages) WaitReady(_ context.Context, _ NodeAgentTarget, image string) error {
	if f.image != image {
		return ErrTargetChanged
	}
	if image == f.failImage {
		return errors.New("node rollout could not become ready")
	}
	return nil
}

func TestFirstUpgradeCanRollBackWithoutOldUpgradeState(t *testing.T) {
	old := Images{Agent: "previous-agent", Tools: "previous-tools"}
	target := Images{Agent: "broken-agent", Tools: "next-tools"}
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster-agent", Namespace: Namespace, UID: "agent-uid"},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "agent", Image: old.Agent, Args: []string{"--mode=cluster", "--image=" + old.Tools}}},
		}}},
		Status: appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1},
	}
	client := fake.NewClientset(deployment, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: CheckpointConfigMap, Namespace: Namespace},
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
	store := ConfigMapCheckpoint{ConfigMaps: client.CoreV1().ConfigMaps(Namespace), JobUID: "job-one", CheckLease: held}
	nodes := &fakeNodeImages{image: "previous-node-agent", target: "next-node-agent"}
	executor := Executor{
		Deployments: client.AppsV1().Deployments(Namespace), ExpectedDeployment: "cluster-agent", NodeAgents: nodes, Checkpoints: store,
		CheckLease: held, HealthTimeout: 5 * time.Millisecond,
	}
	for i := 0; i < 2; i++ {
		if err := executor.Run(t.Context(), ImagePlan{Target: target, NodeImage: "next-node-agent"}, true); !errors.Is(err, ErrRolledBack) {
			t.Fatalf("attempt %d: %v", i, err)
		}
		got, err := executor.Deployments.Get(t.Context(), deployment.Name, metav1.GetOptions{})
		if err != nil || got.Spec.Template.Spec.Containers[0].Image != old.Agent || nodes.image != "previous-node-agent" {
			t.Fatalf("rollback did not restore original state: %v, node image %q", err, nodes.image)
		}
		checkpoint, saved, err := store.Load(t.Context())
		if err != nil || !saved || !checkpoint.RollingBack || checkpoint.Deployment.Before != old {
			t.Fatalf("rollback checkpoint lost: %v", err)
		}
	}
}

func TestExecutorKeepsNodeAgentImageIndependent(t *testing.T) {
	target := Images{Agent: "cluster-target", Tools: "tools-target"}
	const nodeTarget = "node-target"
	deployment := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster-agent", Namespace: Namespace, UID: "agent-uid"},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "agent", Image: "old-cluster", Args: []string{"--mode=cluster", "--image=old-tools"}}},
		}}},
		Status: appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1},
	}
	client := fake.NewClientset(deployment, &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: CheckpointConfigMap, Namespace: Namespace},
	})
	checks := 0
	held := func(context.Context) error {
		checks++
		if checks == 4 {
			return apierrors.NewServiceUnavailable("member API restarting during readiness check")
		}
		return nil
	}
	store := ConfigMapCheckpoint{ConfigMaps: client.CoreV1().ConfigMaps(Namespace), JobUID: "job-two", CheckLease: held}
	nodes := &fakeNodeImages{image: "old-node", target: nodeTarget}
	executor := Executor{
		Deployments: client.AppsV1().Deployments(Namespace), ExpectedDeployment: "cluster-agent", NodeAgents: nodes, Checkpoints: store,
		CheckLease: held, HealthTimeout: 3 * time.Second,
	}
	if err := executor.Run(t.Context(), ImagePlan{Target: target}, true); err == nil {
		t.Fatal("a managed node Agent upgrade accepted a missing node image")
	}
	if _, found, err := store.Load(t.Context()); err != nil || found {
		t.Fatalf("invalid upgrade created a checkpoint: %v, %v", found, err)
	}
	if err := executor.Run(t.Context(), ImagePlan{Target: target, NodeImage: nodeTarget}, true); err != nil {
		t.Fatal(err)
	}
	state, found, err := store.Load(t.Context())
	if err != nil || !found || !state.Completed || state.Target != target || state.NodeImage != nodeTarget || nodes.image != nodeTarget {
		t.Fatalf("unexpected result: node image %q, checkpoint %+v, found %v, error %v", nodes.image, state, found, err)
	}
	if err := executor.Run(t.Context(), ImagePlan{Target: target, NodeImage: "another-node-target"}, true); err == nil {
		t.Fatal("a resumed job accepted a changed node image target")
	}
	// A new attempt whose node rollout fails restores its own baseline,
	// including the node image that differs from the cluster Agent image.
	store.JobUID = "job-three"
	executor.Checkpoints = store
	nodes.target, nodes.failImage = "broken-node", "broken-node"
	broken := Images{Agent: "different-cluster", Tools: "different-tools"}
	if err := executor.Run(t.Context(), ImagePlan{Target: broken, NodeImage: nodes.failImage}, true); !errors.Is(err, ErrRolledBack) {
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
					ObjectMeta: metav1.ObjectMeta{Name: "cluster-agent", Namespace: Namespace, UID: "agent-uid"},
					Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: "agent", Image: "old-agent", Args: []string{"--mode=cluster", "--image=old-tools"}}},
					}}},
					Status: appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1},
				}, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: CheckpointConfigMap, Namespace: Namespace}})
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
					Deployments: client.AppsV1().Deployments(Namespace), ExpectedDeployment: "cluster-agent", CheckLease: held, HealthTimeout: time.Second,
					NodeAgents:  &fakeNodeImages{image: "old-node", target: "next-node", readErr: func() error { return refuse("read node Agents") }},
					Checkpoints: ConfigMapCheckpoint{ConfigMaps: client.CoreV1().ConfigMaps(Namespace), JobUID: "attempt", CheckLease: held},
				}
				run := func() error {
					return executor.Run(t.Context(), ImagePlan{Target: Images{Agent: "next-agent", Tools: "next-tools"}, NodeImage: "next-node"}, true)
				}
				if read == "get deployments" {
					// Only a completed upgrade reads its Deployment outside the rollout.
					if err := run(); err != nil {
						t.Fatal(err)
					}
				}
				failures = 1000
				if err := run(); !errors.Is(err, ErrExecutorInterrupted) {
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
				old := Images{Agent: "old-agent", Tools: "old-tools"}
				target := Images{Agent: "next-agent", Tools: "next-tools"}
				deployment := &appsv1.Deployment{
					ObjectMeta: metav1.ObjectMeta{Name: "cluster-agent", Namespace: Namespace, UID: "agent-uid"},
					Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
						Containers: []corev1.Container{{Name: "agent", Image: old.Agent, Args: []string{"--mode=cluster", "--image=" + old.Tools}}},
					}}},
					Status: appsv1.DeploymentStatus{Replicas: 1, UpdatedReplicas: 1, ReadyReplicas: 1, AvailableReplicas: 1},
				}
				client := fake.NewClientset(deployment, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: CheckpointConfigMap, Namespace: Namespace}})
				cmGVR := corev1.SchemeGroupVersion.WithResource("configmaps")
				outage, completionWrites := true, 0
				client.PrependReactor("update", "configmaps", func(action ktesting.Action) (bool, runtime.Object, error) {
					next := action.(ktesting.UpdateAction).GetObject().(*corev1.ConfigMap)
					checkpoint, found, err := ReadCheckpoint(next, "attempt")
					if err != nil {
						return true, nil, err
					}
					if !found || !checkpoint.Completed {
						return false, nil, nil
					}
					completionWrites++
					if !outage {
						return false, nil, nil
					}
					if lostResponse {
						if err := client.Tracker().Update(cmGVR, next, Namespace); err != nil {
							return true, nil, err
						}
					}
					return true, nil, apierrors.NewServiceUnavailable("completion update response unavailable")
				})
				held := func(context.Context) error { return nil }
				store := ConfigMapCheckpoint{ConfigMaps: client.CoreV1().ConfigMaps(Namespace), JobUID: "attempt", CheckLease: held}
				nodes := &fakeNodeImages{image: "old-node", target: "next-node"}
				executor := Executor{
					Deployments: client.AppsV1().Deployments(Namespace), ExpectedDeployment: "cluster-agent", NodeAgents: nodes,
					CheckLease: held, Checkpoints: store, HealthTimeout: time.Second,
				}
				err := executor.Run(ctx, ImagePlan{Target: target, NodeImage: "next-node"}, true)
				if lostResponse {
					if err != nil || completionWrites != 1 {
						t.Fatalf("already persisted completion was written again: %d writes, %v", completionWrites, err)
					}
				} else {
					if !errors.Is(err, ErrExecutorInterrupted) || !apierrors.IsServiceUnavailable(err) || completionWrites < 2 {
						t.Fatalf("completion outage was not retryable: %d writes, %v", completionWrites, err)
					}
					saved, exists, err := store.Load(ctx)
					if err != nil || !exists || saved.Completed || saved.RollingBack || saved.Deployment.Before != old {
						t.Fatalf("original checkpoint changed during the outage: %+v, %v", saved, err)
					}
					outage = false
					client.ClearActions()
					if err := executor.Run(ctx, ImagePlan{Target: target, NodeImage: "next-node"}, true); err != nil {
						t.Fatalf("replacement executor did not finish the original attempt: %v", err)
					}
					for _, action := range client.Actions() {
						if action.Matches("update", "deployments") {
							t.Fatal("replacement rewrote the already applied Deployment")
						}
					}
				}
				saved, exists, err := store.Load(ctx)
				if err != nil || !exists || !saved.Completed || saved.RollingBack || saved.Deployment.Before != old || nodes.image != "next-node" {
					t.Fatalf("completion lost the original baseline: %+v, image=%s, %v", saved, nodes.image, err)
				}
			})
		})
	}
}
