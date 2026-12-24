package workflow

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	clientset "github.com/rlinf/rlark/api/kubeclients/clientset/versioned/fake"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning/ownership"
	"github.com/rlinf/rlark/apps/rlark/astribot/release"
	"github.com/rlinf/rlark/apps/rlark/pkg/addons"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ktesting "k8s.io/client-go/testing"
)

// A new cluster's Addons are the newest there are: the catalog's when the release states an older one, the release's
// when the catalog has not got it yet, and an installed one that is newer than both stays.
func TestANewClustersAddonsAreTheNewest(t *testing.T) {
	item, _ := addons.Catalog.Get("nvidia-gpu")
	newest := item.Meta().Version
	for name, c := range map[string]struct{ release, installed, want string }{
		"the catalog is ahead of the release": {release: "v0.0.1", installed: "v0.0.1", want: newest},
		"the release is ahead of the catalog": {release: "v99.0.0", installed: "v0.0.1", want: "v99.0.0"},
		"the installed one is ahead of both":  {release: "v0.0.1", installed: "v99.1.0", want: "v99.1.0"},
	} {
		t.Run(name, func(t *testing.T) {
			g := provisionGateway(t, provisionTestNetwork(), &rlarkv1alpha1.Addon{
				ObjectMeta: metav1.ObjectMeta{Name: "nvidia-gpu", Namespace: "rlark-shenzhen-gpu"},
				Spec:       rlarkv1alpha1.AddonSpec{AddonName: "nvidia-gpu", Version: c.installed},
				Status:     rlarkv1alpha1.AddonStatus{Phase: rlarkv1alpha1.AddonPhaseReady},
			})
			g.hooks.PublishAddonPackage = func(_ context.Context, _, addon, version string) (addons.ItemMeta, int, error) {
				var meta addons.ItemMeta
				meta.Name, meta.Version = addon, version
				return meta, 0, nil
			}
			release := provisionRelease{Name: "r", Addons: map[string]release.RecordedAddon{"nvidia-gpu": {Version: c.release, Values: map[string]string{"toolkitImage": "t"}}}}
			if _, err := g.installProvisionAddon(context.Background(), "rlark-shenzhen-gpu", release, provisionAddon{name: "nvidia-gpu"}); err != nil {
				t.Fatal(err)
			}
			addon, err := g.kubeClient.RlinfV1alpha1().Addons("rlark-shenzhen-gpu").Get(context.Background(), "nvidia-gpu", metav1.GetOptions{})
			if err != nil || addon.Spec.Version != c.want || addon.Spec.Values["toolkitImage"] != "t" {
				t.Fatalf("installed %+v (%v), want %s with the release's values", addon.Spec, err, c.want)
			}
		})
	}
}

// checkGateway is a Gateway with a making at its check, and the Job, Task and Pod an earlier check left.
func checkGateway(t *testing.T) (*Service, *rlarkv1alpha1.ClusterProvision) {
	t.Helper()
	p := &rlarkv1alpha1.ClusterProvision{
		ObjectMeta: metav1.ObjectMeta{Name: "rlark-baidu-gpu", UID: "provision", Annotations: map[string]string{provisionClusterReceipt: "cluster"}},
		Status:     rlarkv1alpha1.ClusterProvisionStatus{StagedRunStatus: rlarkv1alpha1.StagedRunStatus{Phase: rlarkv1alpha1.ClusterProvisionRunning, Stage: stageAccept}, Facts: rlarkv1alpha1.ClusterProvisionFacts{NodeName: "gpu-1"}},
	}
	g := provisionGateway(t, provisionTestNetwork(), p,
		&rlarkv1alpha1.Cluster{ObjectMeta: metav1.ObjectMeta{Name: p.Name, UID: "cluster", Annotations: map[string]string{ownership.ProvisionUID: "provision"}}, Spec: rlarkv1alpha1.ClusterSpec{AgentNamespace: p.Name}},
		&rlarkv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "check-baidu-gpu", UID: "earlier"}},
		&rlarkv1alpha1.Task{ObjectMeta: metav1.ObjectMeta{Name: "check", Namespace: p.Name, Labels: map[string]string{"rlinf.io/job": "check-baidu-gpu"}}},
		&rlarkv1alpha1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "check-pod", Namespace: p.Name, Labels: map[string]string{rlarkv1alpha1.PodLabelTaskName: "check"}}})
	record := provisionTestRecord()
	record.Data["images.json"] = strings.Replace(record.Data["images.json"], "{", `{"cluster-check":"ubuntu",`, 1)
	if _, err := g.rawClient.CoreV1().ConfigMaps(record.Namespace).Update(context.Background(), record, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	return g, p
}

// The check waits for an earlier check's Job to be gone before it submits its own, and goes on over a read that fails.
func TestTheCheckWaitsForAnEarlierChecksJobToBeGone(t *testing.T) {
	g, p := checkGateway(t)
	kube := g.kubeClient.(*clientset.Clientset)
	deleting := 0
	kube.PrependReactor("delete", "jobs", func(ktesting.Action) (bool, runtime.Object, error) {
		if deleting == 0 {
			deleting = 3
			return true, nil, nil
		}
		return false, nil, nil
	})
	kube.PrependReactor("get", "jobs", func(ktesting.Action) (bool, runtime.Object, error) {
		if deleting--; deleting == 1 {
			return true, nil, errors.New("connect: connection refused")
		} else if deleting == 0 {
			return false, nil, kube.Tracker().Delete(rlarkv1alpha1.SchemeGroupVersion.WithResource("jobs"), "", "check-baidu-gpu")
		}
		return false, nil, nil
	})
	g.hooks.FetchPodLogs = func(context.Context, string, string, string) (string, error) { return "node=gpu-1\n", nil }
	readback, err := testProvisionRun(g, nil, p).accept(context.Background())
	if err != nil || !strings.Contains(readback, "node=gpu-1") {
		t.Fatalf("accept = %q, %v", readback, err)
	}
}

// The Gateway stopped while the check ran: the next one deletes the Job, which holds a GPU.
func TestARestartDeletesTheCheckJobOfAnInterruptedMaking(t *testing.T) {
	g, _ := checkGateway(t)
	if err := g.InterruptProvisions(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := g.kubeClient.RlinfV1alpha1().Jobs().Get(context.Background(), "check-baidu-gpu", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("the check Job: %v", err)
	}
}

func TestAnUnreadLogOfTheCheckJobSaysWhy(t *testing.T) {
	g, _ := checkGateway(t)
	g.hooks.FetchPodLogs = func(context.Context, string, string, string) (string, error) {
		return "", errors.New("the agent is not connected")
	}
	if out, err := g.jobOutput(context.Background(), "check-baidu-gpu"); out != "" || err == nil || !strings.Contains(err.Error(), "the agent is not connected") {
		t.Fatalf("output %q, %v", out, err)
	}
}

// A wait goes on over a read that fails, and says why the last one did when its time is up.
func TestAWaitGoesOnOverAFailedLook(t *testing.T) {
	g := &Service{waitStep: time.Millisecond}
	looks := 0
	refused := errors.New("connection refused")
	late := func() string { return "not Ready" }
	if err := g.await(time.Minute, late, func() (bool, error) { looks++; return looks == 2, map[int]error{1: refused}[looks] }); err != nil || looks != 2 {
		t.Fatalf("%v after %d looks", err, looks)
	}
	if err := g.await(0, late, func() (bool, error) { return false, refused }); !errors.Is(err, refused) || !strings.HasPrefix(err.Error(), "not Ready") {
		t.Fatalf("err = %v", err)
	}
}

// An Addon whose status moves on is waited for, over a read that fails, until it is Ready.
func TestAnAddonThatMovesOnIsWaitedFor(t *testing.T) {
	g := provisionGateway(t, provisionTestNetwork())
	statuses := []rlarkv1alpha1.AddonStatus{
		{Phase: "Installing", Message: "image 1 of 2"}, {}, {Phase: "Installing", Message: "image 2 of 2"}, {Phase: rlarkv1alpha1.AddonPhaseReady},
	}
	looks := 0
	g.kubeClient.(*clientset.Clientset).PrependReactor("get", "addons", func(ktesting.Action) (bool, runtime.Object, error) {
		status := statuses[looks]
		looks++
		if status.Phase == "" {
			return true, nil, errors.New("connect: connection refused")
		}
		return true, &rlarkv1alpha1.Addon{Status: status}, nil
	})
	if err := g.awaitAddonReady(t.Context(), "rlark-baidu-gpu", "site-registry"); err != nil || looks != len(statuses) {
		t.Fatalf("%v after %d looks", err, looks)
	}
}
