package stations

import (
	"cmp"
	"context"
	"net/url"
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/fields"
)

// RunningImage is a running container and its image.
type RunningImage struct {
	Namespace string `json:"namespace"`
	Pod       string `json:"pod"`
	Container string `json:"container"`
	Image     string `json:"image"`
	ImageID   string `json:"imageID,omitempty"`
}

// RunningImages is the images of the containers that run on the station's Node, which must be the instance uid. A Pod names
// its node without a UID: the Node is checked on both sides of the read, so that a name used again meanwhile cannot mix
// two instances.
func (read MemberReader) RunningImages(ctx context.Context, agentID, name, uid string) ([]RunningImage, error) {
	if _, err := read.StationNode(ctx, agentID, name, uid); err != nil {
		return nil, err
	}
	images, err := read.nodeImages(ctx, agentID, name)
	if err != nil {
		return nil, err
	}
	_, err = read.StationNode(ctx, agentID, name, uid)
	return images, err
}

// nodeImages lists, page by page, the images of the running containers of the node's Pods that have not ended.
func (read MemberReader) nodeImages(ctx context.Context, agentID, name string) ([]RunningImage, error) {
	query := url.Values{"fieldSelector": {fields.OneTermEqualSelector("spec.nodeName", name).String()}, "limit": {"200"}}
	images := []RunningImage{}
	for {
		var page corev1.PodList
		if _, err := read.readObject(ctx, agentID, "/api/v1/pods?"+query.Encode(), noReadLimit, &page); err != nil {
			return nil, err
		}
		for _, pod := range page.Items {
			images = append(images, runningContainers(&pod)...)
		}
		if page.Continue == "" {
			break
		}
		query.Set("continue", page.Continue)
	}
	slices.SortFunc(images, func(a, b RunningImage) int {
		return cmp.Or(cmp.Compare(a.Namespace, b.Namespace), cmp.Compare(a.Pod, b.Pod), cmp.Compare(a.Container, b.Container))
	})
	return images, nil
}

// runningContainers are the images of the Pod's running containers; a Pod that ended has none.
func runningContainers(pod *corev1.Pod) []RunningImage {
	if pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded {
		return nil
	}
	var images []RunningImage
	statuses := slices.Concat(pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses, pod.Status.EphemeralContainerStatuses)
	for _, status := range statuses {
		if status.State.Running != nil {
			images = append(images, RunningImage{pod.Namespace, pod.Name, status.Name, status.Image, status.ImageID})
		}
	}
	return images
}
