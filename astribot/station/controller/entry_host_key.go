package controller

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strings"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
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
func (d *InstallerJoinDriver) rotateEntryHostKey(ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress) (bool, string, error) {
	if !class.Spec.Access.Entry.RotateHostKey {
		return true, op.Status.NodeUID, nil
	}
	admission := &stationv1alpha1.NodeAdmission{}
	if err := d.Reader.Get(ctx, types.NamespacedName{Namespace: op.Namespace, Name: op.Spec.Admission}, admission); err != nil {
		return false, "", fmt.Errorf("read NodeAdmission %s: %w", op.Spec.Admission, err)
	}
	entry, sudo, err := dialEntry(ctx, class, accounts, at)
	var mismatch *SSHHostKeyMismatchError
	if errors.As(err, &mismatch) && mismatch.Received == admission.Annotations[EntryHostKeyAnnotation] {
		return true, op.Status.NodeUID, nil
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
		if err := d.Writer.Patch(ctx, admission, patch); err != nil {
			return false, "", fmt.Errorf("record the entry device's host key: %w", err)
		}
	}
	member, err := d.Members.Client(ctx, op.Spec.ClusterID)
	if err != nil {
		return false, "", fmt.Errorf("connect member cluster: %w", err)
	}
	annotation := fmt.Sprintf(`{"metadata":{"annotations":{%q:%q}}}`, EntryHostKeyAnnotation, next)
	if _, err := member.CoreV1().Nodes().Patch(ctx, op.Spec.NodeName, types.MergePatchType, []byte(annotation), metav1.PatchOptions{}); err != nil {
		return false, "", fmt.Errorf("record the entry device's host key on the node: %w", err)
	}
	if _, err := RunNodeSudoScript(ctx, entry, entryHostKeyActivateScript, sudo); err != nil {
		return false, "", fmt.Errorf("put the entry device's host keys in place: %w", err)
	}
	// The next pass sees the device show the key that was written down.
	return false, op.Status.NodeUID, nil
}
