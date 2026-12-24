package controller

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// EntryHostKeyAnnotation is, on a NodeAdmission and on the member Node,
// the SSH host key the machine's entry device got when the machine joined.
const EntryHostKeyAnnotation = "rlark.io/entry-host-key"

var (
	//go:embed scripts/entry-host-key.sh
	entryHostKeyScript string
	//go:embed scripts/entry-host-key-activate.sh
	entryHostKeyActivateScript string
)

// rotateEntryHostKey gives the entry device host keys of its own. The new
// key is written down (on the NodeAdmission and the member Node) before the
// device shows it, so a device that no longer shows the factory's key shows
// one that is known.
func (s machineStage) rotateEntryHostKey(ctx context.Context) (done bool, nodeUID string, err error) {
	if !s.class.Spec.Access.Entry.RotateHostKey {
		return true, s.op.Status.NodeUID, nil
	}
	admission, err := s.admission(ctx)
	if err != nil {
		return false, "", err
	}
	entry, sudo, err := s.dialEntry(ctx)
	var mismatch *SSHHostKeyMismatchError
	if errors.As(err, &mismatch) && mismatch.Received == admission.Annotations[EntryHostKeyAnnotation] {
		return true, s.op.Status.NodeUID, nil
	}
	if err != nil {
		return false, "", err
	}
	defer entry.Close()
	output, err := RunNodeSudoScript(ctx, entry, entryHostKeyScript, sudo)
	if err != nil {
		return false, "", fmt.Errorf("make the entry device's host keys: %w", err)
	}
	next := strings.TrimSpace(string(output))
	if !strings.HasPrefix(next, "SHA256:") {
		return false, "", errors.New("the entry device did not name its new host key")
	}
	if admission.Annotations[EntryHostKeyAnnotation] != next {
		patch := client.MergeFrom(admission.DeepCopy())
		metav1.SetMetaDataAnnotation(&admission.ObjectMeta, EntryHostKeyAnnotation, next)
		if err := s.Writer.Patch(ctx, admission, patch); err != nil {
			return false, "", fmt.Errorf("record the entry device's host key: %w", err)
		}
	}
	member, err := s.Members.Client(ctx, s.op.Spec.ClusterID)
	if err != nil {
		return false, "", fmt.Errorf("connect member cluster: %w", err)
	}
	annotation := fmt.Sprintf(`{"metadata":{"annotations":{%q:%q}}}`, EntryHostKeyAnnotation, next)
	if _, err := member.CoreV1().Nodes().Patch(ctx, s.op.Spec.NodeName, types.MergePatchType, []byte(annotation), metav1.PatchOptions{}); err != nil {
		return false, "", fmt.Errorf("record the entry device's host key on the node: %w", err)
	}
	if _, err := RunNodeSudoScript(ctx, entry, entryHostKeyActivateScript, sudo); err != nil {
		return false, "", fmt.Errorf("put the entry device's host keys in place: %w", err)
	}
	// The next pass sees the device show the key that was written down.
	return false, s.op.Status.NodeUID, nil
}
