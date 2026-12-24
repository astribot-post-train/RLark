package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodessh"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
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

	joinStateScript    = "systemctl is-active -q " + sshJoinUnit + " && echo active=yes; echo \"last=$(tail -n 1 " + sshJoinLog + " 2>/dev/null)\""
	joinReceiptsScript = "grep -E '^(" + joinAttemptLogPrefix + "|" + joinNodeUIDLogPrefix + ")' " + sshJoinLog + " || true"
	joinFollowScript   = "tail -n +1 -F " + sshJoinLog + " 2>/dev/null & t=$!; while systemctl is-active -q " + sshJoinUnit + "; do sleep 1; done; sleep 1; kill $t"
)

// joinStartScript starts the code's line as the unit. The log of an earlier join goes first, and the attempt header
// tells this one's from a log that survives all the same.
func joinStartScript(j *rlarkv1alpha1.NodeJoin, command string) string {
	header := nodessh.Quote(joinAttemptLogPrefix + string(j.UID))
	line := "exec >" + sshJoinLog + " 2>&1; printf '%s\\n' " + header + "; (" + command + "); echo \"" + sshJoinExit + "$?\""
	return "rm -f " + sshJoinLog + " && systemd-run --unit=" + sshJoinUnit + " --collect --quiet /bin/sh -c " + nodessh.Quote(line)
}

func (r *nodeJoinRun) install(ctx context.Context, j *rlarkv1alpha1.NodeJoin) (string, error) {
	machine, err := r.needMachine(ctx)
	if err != nil {
		return "", err
	}
	facts := &j.Status.Facts
	admission := types.NamespacedName{Namespace: r.namespace, Name: j.Spec.NodeName}
	out, err := machine.Run(ctx, joinStateScript, nil, nil)
	if err != nil {
		return "", err
	}
	state := provisioning.OutputValues(out)
	succeeded := false
	if facts.AdmissionIssuedAt != nil {
		receipt, err := machine.Run(ctx, joinReceiptsScript, nil, nil)
		if err != nil {
			return "", err
		}
		if err := r.g.recordJoinedNodeUID(ctx, j, receipt); err != nil {
			return "", err
		}
		// Until this join's line starts, the log on the machine may be an earlier join's.
		succeeded = state["last"] == sshJoinExit+"0" && strings.Contains(receipt, joinAttemptLogPrefix+string(j.UID)+"\n")
	}
	switch {
	case state["active"] == "yes":
		// Follow the original unit after a Gateway restart.
	case succeeded:
		return r.installReadback(ctx, admission, sshJoinExit+"0"), nil
	default:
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
	machineIntent := map[string]any{"category": nodeJoinServer}
	if model := j.Annotations[NodeJoinModelAnnotation]; model != "" {
		machineIntent["model"] = model
	}
	request := &stationidentity.IssueAdmissionRequest{ClusterID: j.Spec.ClusterID, NodeName: j.Spec.NodeName, Labels: joinLabels, Machine: machineIntent}
	issued, _, refused := r.g.admissionService().Issue(ctx, j.Spec.RequestedBy, r.namespace, request, map[string]string{
		stationidentity.AdmissionSSHLoginAnnotation: joinLogin(j), stationidentity.AdmissionSSHHostKeyAnnotation: j.Status.HostKey, stationidentity.SSHJoinUIDAnnotation: string(j.UID),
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
	if out, err := machine.Run(ctx, joinStartScript(j, issued.Command), nil, nil); err != nil {
		return fmt.Errorf("start the join on the machine (is one already running?): %s: %w", strings.TrimSpace(out), err)
	}
	return nil
}

// followInstall follows the unit rlark-join to its end, and records the Node UID its installer reports.
func (r *nodeJoinRun) followInstall(ctx context.Context, machine provisioning.Machine, j *rlarkv1alpha1.NodeJoin, admission types.NamespacedName) (string, error) {
	last, status := "", ""
	var receipts []string
	_, err := machine.Run(ctx, joinFollowScript, nil, func(line string) {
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
func (r *nodeJoinRun) installReadback(ctx context.Context, admission types.NamespacedName, ended string) string {
	object, err := r.g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(admission.Namespace).Get(ctx, admission.Name, metav1.GetOptions{})
	if err != nil {
		return ended
	}
	view := stationidentity.AdmissionView(object, time.Now())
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
	patch, _ := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": map[string]string{stationidentity.AdmissionInstallFailureAnnotation: failure}}})
	if _, err := g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(admission.Namespace).Patch(ctx, admission.Name, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		log.FromContext(ctx).WithName("node-join").Error(err, "mark the install failure on the admission", "admission", admission.String())
	}
}
