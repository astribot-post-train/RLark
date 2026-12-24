package release

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// podOwner is what a Pod is of: "<cluster> <namespace>/<owner>", the owner being its Deployment, DaemonSet or
// StatefulSet. A Deployment may make a new Pod before it takes the old one away (surges); the others do not.
type podOwner struct {
	name   string
	surges bool
}

// Pods is the owner of every Pod of the member clusters by its uid. A Job's Pods and those being deleted are not
// among them.
func (s *Site) Pods(ctx context.Context) (map[string]podOwner, error) {
	pods := map[string]podOwner{}
	for name, member := range s.Members {
		list, err := member.CoreV1().Pods("").List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, fmt.Errorf("cluster %s: %w", name, err)
		}
		for _, pod := range list.Items {
			// A Job's Pod (a CronJob's through its Job) is made on the Job's own time, never by a release.
			if pod.DeletionTimestamp != nil || len(pod.OwnerReferences) > 0 && pod.OwnerReferences[0].Kind == "Job" {
				continue
			}
			pods[string(pod.UID)] = podOwner{
				name:   name + " " + pod.Namespace + "/" + ownerOf(pod),
				surges: len(pod.OwnerReferences) > 0 && pod.OwnerReferences[0].Kind == "ReplicaSet",
			}
		}
	}
	return pods, nil
}

// ownerOf is the name of the Deployment, DaemonSet or StatefulSet a Pod is of, the Pod's own where it is of none.
func ownerOf(pod corev1.Pod) string {
	if len(pod.OwnerReferences) == 0 {
		return pod.Name
	}
	owner := pod.OwnerReferences[0]
	if owner.Kind == "ReplicaSet" {
		// <deployment>-<pod-template-hash>
		if at := strings.LastIndex(owner.Name, "-"); at > 0 {
			return owner.Name[:at]
		}
	}
	return owner.Name
}

// checkRecreated logs the Pods made anew since before and fails for those that took the place of another, of an owner
// the stage does not replace. What only gained Pods meanwhile, such as a Run submitted during the stage, stops nothing.
func (r *Run) checkRecreated(ctx context.Context, stage Stage, current State, before map[string]podOwner, started time.Time) error {
	after, err := r.Site.Pods(ctx)
	if err != nil {
		return err
	}
	recreates := slices.Clone(stage.Recreates)
	if of := stageKinds[stage.Name].recreates; of != nil {
		recreates = append(recreates, of(current)...)
	}
	recreated, replaced := recreatedOwners(before, after)
	var made, unexpected []string
	for _, owner := range slices.Sorted(maps.Keys(recreated)) {
		made = append(made, fmt.Sprintf("%s(%d)", owner, recreated[owner]))
		_, object, _ := strings.Cut(owner, " ")
		ofTheStage := slices.ContainsFunc(recreates, func(pattern string) bool { return matched(pattern, object) })
		if replaced[owner] && !ofTheStage {
			unexpected = append(unexpected, owner)
		}
	}
	if len(made) == 0 {
		made = []string{"none"}
	}
	r.log.printf("%s: done in %s; Pods made anew: %s", stage.Name, time.Since(started).Round(time.Second), strings.Join(made, " "))
	if len(unexpected) > 0 {
		return errors.New("Pods were made anew that this stage does not replace: " + strings.Join(unexpected, ", "))
	}
	return nil
}

// recreatedOwners are the owners with Pods made since before, with how many, and the owners that lost one or may have.
func recreatedOwners(before, after map[string]podOwner) (recreated map[string]int, replaced map[string]bool) {
	recreated, replaced = map[string]int{}, map[string]bool{}
	for uid, owner := range after {
		if _, was := before[uid]; !was {
			recreated[owner.name]++
		}
	}
	for uid, owner := range before {
		if _, stays := after[uid]; !stays || owner.surges {
			replaced[owner.name] = true
		}
	}
	return recreated, replaced
}
