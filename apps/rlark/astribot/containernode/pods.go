package containernode

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/types"
	coreinformers "k8s.io/client-go/informers/core/v1"
	"k8s.io/client-go/tools/cache"
)

// pods runs the Pods bound to this node: one worker per Pod reconciles its
// containers from the Pod as it is now, so repeated or lost events do no harm.
type pods struct {
	cfg      Config
	c        *cluster
	address  string
	gpus     *gpus
	images   *images
	volumes  *volumes
	informer cache.SharedIndexInformer

	mu      sync.Mutex
	workers map[types.UID]*podWorker
}

func newPods(cfg Config, c *cluster, address string, g *gpus) *pods {
	informer := coreinformers.NewFilteredPodInformer(c.client, metav1.NamespaceAll, 0, cache.Indexers{}, func(o *metav1.ListOptions) {
		o.FieldSelector = fields.OneTermEqualSelector("spec.nodeName", cfg.NodeName).String()
	})
	return &pods{cfg: cfg, c: c, address: address, gpus: g, images: newImages(cfg, c), volumes: newVolumes(cfg, c),
		informer: informer, workers: map[types.UID]*podWorker{}}
}

// pruneImages looks every five minutes, as the kubelet does, whether the image
// cache has to make room on the disk.
func (p *pods) pruneImages(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(5 * time.Minute):
		}
		inUse := map[string]bool{}
		p.mu.Lock()
		for _, w := range p.workers {
			w.mu.Lock()
			for _, c := range w.containers {
				inUse[c.imageID] = true
			}
			w.mu.Unlock()
		}
		p.mu.Unlock()
		if err := p.images.prune(inUse, p.images.diskUsed); err != nil {
			slog.Error("prune the image cache", "err", err)
		}
	}
}

func (p *pods) run(ctx context.Context) error {
	_, err := p.informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    func(obj any) { p.notify(ctx, obj.(*corev1.Pod)) },
		UpdateFunc: func(_, obj any) { p.notify(ctx, obj.(*corev1.Pod)) },
		DeleteFunc: func(obj any) {
			if tombstone, ok := obj.(cache.DeletedFinalStateUnknown); ok {
				obj = tombstone.Obj
			}
			p.notify(ctx, obj.(*corev1.Pod))
		},
	})
	if err != nil {
		return err
	}
	go p.informer.Run(ctx.Done())
	if !cache.WaitForCacheSync(ctx.Done(), p.informer.HasSynced) {
		return ctx.Err()
	}
	p.removeGone()
	<-ctx.Done()
	return nil
}

// removeGone cleans up after pods deleted for good while the agent was down:
// their directories and GPUs are left, and no worker will ever see them again.
// GPUs are kept on shared storage, so they outlive the directories of a replaced
// machine. What is left is read before the store, so a pod added meanwhile is known.
func (p *pods) removeGone() {
	left := p.gpus.holders()
	entries, _ := os.ReadDir(filepath.Join(p.cfg.WorkDirectory, "pods"))
	for _, entry := range entries {
		left = append(left, types.UID(entry.Name()))
	}
	known := map[types.UID]bool{}
	for _, obj := range p.informer.GetStore().List() {
		known[obj.(*corev1.Pod).UID] = true
	}
	for _, uid := range left {
		if !known[uid] {
			known[uid] = true
			err := errors.Join(p.volumes.remove(uid), p.gpus.release(uid), os.RemoveAll(filepath.Join(p.cfg.WorkDirectory, "pods", string(uid))))
			slog.Info("removed a pod left from an earlier run", "uid", uid, "error", err)
		}
	}
}

// notify wakes the pod's worker, starting one for a pod seen the first time.
func (p *pods) notify(ctx context.Context, pod *corev1.Pod) {
	p.mu.Lock()
	w := p.workers[pod.UID]
	if w == nil {
		w = newWorker(ctx, p, pod)
		p.workers[pod.UID] = w
		go w.run(ctx)
	}
	p.mu.Unlock()
	if pod.DeletionTimestamp != nil {
		w.cancelStart() // a pull or mount in progress must not hold up the deletion
	}
	w.notify()
}

// lookup finds a container of a pod this agent runs and returns it with its
// worker's lock held; the caller unlocks w.mu.
func (p *pods) lookup(namespace, name, container string) (*podWorker, *container, error) {
	obj, ok, _ := p.informer.GetStore().GetByKey(namespace + "/" + name)
	if !ok {
		return nil, nil, fmt.Errorf("pod %s/%s not found", namespace, name)
	}
	p.mu.Lock()
	w := p.workers[obj.(*corev1.Pod).UID]
	p.mu.Unlock()
	if w == nil || w.containers[container] == nil {
		return nil, nil, fmt.Errorf("container %q not found in pod %s/%s", container, namespace, name)
	}
	w.mu.Lock()
	return w, w.containers[container], nil
}

// logFile is the CRI log of the container's current run, or of the run
// before it: run n writes logs/<container>/<n>.log, n being its restartCount.
func (p *pods) logFile(namespace, name, container string, previous bool) (string, error) {
	w, st, err := p.lookup(namespace, name, container)
	if err != nil {
		return "", err
	}
	defer w.mu.Unlock()
	run := st.restarts
	if previous {
		run--
	}
	if !st.ran || run < 0 {
		return "", fmt.Errorf("container %q in pod %s/%s has no such run", container, namespace, name)
	}
	return filepath.Join(w.dir, "logs", container, fmt.Sprintf("%d.log", run)), nil
}

// container is the spec of a running container, for exec.
func (p *pods) container(namespace, name, container string) (containerSpec, error) {
	w, st, err := p.lookup(namespace, name, container)
	if err != nil {
		return containerSpec{}, err
	}
	defer w.mu.Unlock()
	if st.state.Running == nil {
		return containerSpec{}, fmt.Errorf("container %q in pod %s/%s is not running", container, namespace, name)
	}
	return st.spec, nil
}

func (p *pods) provided(pod *corev1.Pod) bool {
	owner := metav1.GetControllerOf(pod)
	return owner != nil && owner.Kind == "DaemonSet" && slices.Contains(p.cfg.Provided, pod.Namespace+"/"+owner.Name)
}
