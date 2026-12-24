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
func (d *InstallerJoinDriver) rotateEntryHostKey(
	ctx context.Context, op *stationv1alpha1.NodeOperation, class *stationv1alpha1.NodeClass, accounts classAccounts, at MachineAddress,
) (done bool, nodeUID string, err error) {
	if !class.Spec.Access.Entry.RotateHostKey {
		return true, op.Status.NodeUID, nil
	}
	admission, err := readAdmission(ctx, d.Reader, op.Namespace, op.Spec.Admission)
	if err != nil {
		return false, "", err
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
	if err := d.recordEntryHostKey(ctx, op, admission, next); err != nil {
		return false, "", err
	}
	if _, err := RunNodeSudoScript(ctx, entry, entryHostKeyActivateScript, sudo); err != nil {
		return false, "", fmt.Errorf("put the entry device's host keys in place: %w", err)
	}
	// The next pass sees the device show the key that was written down.
	return false, op.Status.NodeUID, nil
}

// recordEntryHostKey writes the entry device's new key on the NodeAdmission, then on the member Node.
func (d *InstallerJoinDriver) recordEntryHostKey(
	ctx context.Context, op *stationv1alpha1.NodeOperation, admission *stationv1alpha1.NodeAdmission, key string,
) error {
	if admission.Annotations[EntryHostKeyAnnotation] != key {
		patch := client.MergeFrom(admission.DeepCopy())
		metav1.SetMetaDataAnnotation(&admission.ObjectMeta, EntryHostKeyAnnotation, key)
		if err := d.Writer.Patch(ctx, admission, patch); err != nil {
			return fmt.Errorf("record the entry device's host key: %w", err)
		}
	}
	member, err := d.Members.Client(ctx, op.Spec.ClusterID)
	if err != nil {
		return fmt.Errorf("connect member cluster: %w", err)
	}
	annotation := fmt.Sprintf(`{"metadata":{"annotations":{%q:%q}}}`, EntryHostKeyAnnotation, key)
	if _, err := member.CoreV1().Nodes().Patch(ctx, op.Spec.NodeName, types.MergePatchType, []byte(annotation), metav1.PatchOptions{}); err != nil {
		return fmt.Errorf("record the entry device's host key on the node: %w", err)
	}
	return nil
}
