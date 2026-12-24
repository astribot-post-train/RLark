package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodeadmission"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

// A machine joined by SSH runs the line of its code exactly as an operator would type it, as a unit of its own
// systemd: the join goes on when the Gateway's connection ends, and a retry follows the unit that still runs.
const (
	sshJoinUnit = "rlark-join"
	sshJoinLog  = "/var/log/rlark-join.log"
	// sshJoinExit is the last line the unit writes: the line's exit status.
	sshJoinExit = "rlark-join exit "
	// joinAttemptLogPrefix heads the log with the join's UID; the installer writes its Node's UID after
	// joinNodeUIDLogPrefix.
	joinAttemptLogPrefix = "RLARK_SSH_JOIN "
	joinNodeUIDLogPrefix = "RLARK_JOIN_NODE_UID "
)

func (r *nodeJoinRun) install(ctx context.Context, j *rlarkv1alpha1.NodeJoin) (string, error) {
	machine, err := r.needMachine(ctx)
	if err != nil {
		return "", err
	}
	facts := &j.Status.Facts
	admission := types.NamespacedName{Namespace: r.namespace, Name: j.Spec.NodeName}
	out, err := machine.Run(ctx, joinUnitScript(j, "unit_state", ""), nil, nil)
	if err != nil {
		return "", err
	}
	state := provisioning.OutputValues(out)
	succeeded := false
	if facts.AdmissionIssuedAt != nil {
		receipt, err := machine.Run(ctx, joinUnitScript(j, "unit_receipts", ""), nil, nil)
		if err != nil {
			return "", err
		}
		if err := r.g.recordJoinedNodeUID(ctx, j, receipt); err != nil {
			return "", err
		}
		// Until this join's line starts, the log on the machine may be an earlier join's.
		succeeded = state["last"] == sshJoinExit+"0" && strings.Contains(receipt, joinAttemptLogPrefix+string(j.UID)+"\n")
	}
	// A unit that still runs, after a Gateway restart, is followed as it is.
	running := state["active"] == "yes"
	if !running && succeeded {
		return r.installReadback(ctx, admission, sshJoinExit+"0"), nil
	}
	if !running {
		if err := r.startInstall(ctx, machine, j); err != nil {
			return "", err
		}
	}
	return r.followInstall(ctx, machine, j, admission)
}

// startInstall issues the machine's code and starts its line as the unit rlark-join.
func (r *nodeJoinRun) startInstall(ctx context.Context, machine provisioning.Machine, j *rlarkv1alpha1.NodeJoin) error {
	if j.Annotations[nodeJoinNodeUID] != "" {
		return errors.New("this SSH join already recorded a Node UID; refusing to issue a new code")
	}
	joinLabels := map[string]string{}
	_ = json.Unmarshal([]byte(j.Annotations[nodeJoinInstallLabelsAnnotation]), &joinLabels)
	request := &nodeadmission.IssueRequest{
		ClusterID: j.Spec.ClusterID, NodeName: j.Spec.NodeName, Labels: joinLabels,
		Machine: &stationv1alpha1.NodeMachine{
			Category: stationv1alpha1.MachineCategoryServer, Model: j.Annotations[rlarkv1alpha1.NodeJoinModelAnnotation],
		},
	}
	issued, refused := r.g.admissionService().Issue(ctx, j.Spec.RequestedBy, r.namespace, request, map[string]string{
		nodeadmission.SSHLoginAnnotation:     joinLoginOf(j).String(),
		nodeadmission.SSHHostKeyAnnotation:   j.Status.HostKey,
		stationv1alpha1.SSHJoinUIDAnnotation: string(j.UID),
	})
	if refused != nil {
		return fmt.Errorf("issue the join code: %w", refused)
	}
	now := metav1.Now()
	j.Status.Facts.AdmissionIssuedAt = &now
	addTiming(&j.Status.Facts, "code issued", now.Time)
	// Written before the line starts: a retry after a Gateway restart finds the code issued and reads the unit's
	// end instead of issuing another code and joining the machine a second time.
	if err := r.saveFacts(ctx); err != nil {
		return fmt.Errorf("record the issued code: %w", err)
	}
	if out, err := machine.Run(ctx, joinUnitScript(j, "start_unit", issued.Command), nil, nil); err != nil {
		return fmt.Errorf("start the join on the machine (is one already running?): %s: %w", strings.TrimSpace(out), err)
	}
	return nil
}

// followInstall follows the unit rlark-join to its end, and records the Node UID its installer reports.
func (r *nodeJoinRun) followInstall(
	ctx context.Context, machine provisioning.Machine, j *rlarkv1alpha1.NodeJoin, admission types.NamespacedName,
) (string, error) {
	last, status := "", ""
	var receipts []string
	_, err := machine.Run(ctx, joinUnitScript(j, "follow_unit", ""), nil, func(line string) {
		if strings.HasPrefix(line, joinAttemptLogPrefix) || strings.HasPrefix(line, joinNodeUIDLogPrefix) {
			receipts = append(receipts, line)
			return
		}
		if code, ended := strings.CutPrefix(line, sshJoinExit); ended {
			status = code
			return
		}
		if line = strings.TrimSpace(line); line != "" {
			last = line
			r.line(ctx, stageInstall, line)
		}
	})
	uidErr := r.g.recordJoinedNodeUID(ctx, j, strings.Join(receipts, "\n"))
	switch {
	case err != nil:
		return "", errors.Join(fmt.Errorf("lost the join on the machine before its end (see %s on the machine): %w", sshJoinLog, err), uidErr)
	case status == "":
		return "", errors.Join(fmt.Errorf("the join on the machine wrote no end (see %s on the machine); its last line: %s", sshJoinLog, last), uidErr)
	case status != "0":
		failure := "the installer stopped (exit " + status + "): " + last
		r.g.markInstallFailure(admission, failure)
		return r.installReadback(ctx, admission, sshJoinExit+status), errors.Join(errors.New(failure), uidErr)
	case uidErr != nil:
		return "", uidErr
	}
	return r.installReadback(ctx, admission, sshJoinExit+"0; "+last), nil
}

// installReadback is the admission's story of the code, and how the line ended.
func (r *nodeJoinRun) installReadback(ctx context.Context, name types.NamespacedName, ended string) string {
	admission, err := typedobject.Get[stationv1alpha1.NodeAdmission](ctx, r.g.admissions(name.Namespace), name.Name)
	if err != nil {
		return ended
	}
	view := nodeadmission.ViewOf(&admission, time.Now())
	readback := fmt.Sprintf("code issued by %s at %s", view.IssuedBy, view.IssuedAt)
	if view.RedeemedAt != "" {
		readback += fmt.Sprintf("; redeemed at %s (admission %s, tunnel %s)", view.RedeemedAt, view.State, view.TunnelAddress)
	}
	return readback + "; " + ended
}

func (g *Service) markInstallFailure(admission types.NamespacedName, failure string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if len(failure) > 1000 {
		failure = strings.ToValidUTF8(failure[:1000], "")
	}
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{
		"annotations": map[string]string{nodeadmission.InstallFailureAnnotation: failure},
	}})
	admissions := g.admissions(admission.Namespace)
	if _, err := admissions.Patch(ctx, admission.Name, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		log.FromContext(ctx).WithName("node-join").Error(err, "mark the install failure on the admission", "admission", admission.String())
	}
}
