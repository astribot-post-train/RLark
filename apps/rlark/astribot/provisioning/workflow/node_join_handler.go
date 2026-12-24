package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/rlinf/rlark/api/kubeclients/clientset/versioned"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodessh"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/util/retry"
)

// nodeJoinClusterLabel holds a NodeJoin's cluster, by which a cluster's joins are listed.
const nodeJoinClusterLabel = "rlark.io/cluster"

type createNodeJoinRequest struct {
	ClusterID        string            `json:"cluster_id"`
	MachineName      string            `json:"machine_name,omitempty"`
	HostKey          string            `json:"host_key,omitempty"`
	HostKeyAlgorithm string            `json:"host_key_algorithm,omitempty"`
	MachineType      string            `json:"machine_type,omitempty"`
	MachineModel     string            `json:"machine_model,omitempty"`
	Labels           map[string]string `json:"labels,omitempty"`
	Address          string            `json:"address"`
	// Port is the machine's SSH port, 22 when it is not given.
	Port         int32  `json:"port,omitempty"`
	User         string `json:"user"`
	Password     string `json:"password"`
	SudoPassword string `json:"sudo_password,omitempty"`
	// NodeName is the node's name; empty takes the machine's host name.
	NodeName string `json:"node_name,omitempty"`
	// TunnelEndpoint is the ip:port other sites dial for the machine's tunnel, when it joins through one; empty, the
	// address at port 51820, which must then be an IPv4 address.
	TunnelEndpoint string `json:"tunnel_endpoint,omitempty"`
}

// nodeJoinRequest retries a join from the stage it stopped at, or clears it. User, when given, is the account to log
// in with from now on; MachineGone (clear) says the machine is not there to be put back.
type nodeJoinRequest struct {
	Password     string `json:"password"`
	SudoPassword string `json:"sudo_password,omitempty"`
	User         string `json:"user"`
	MachineGone  bool   `json:"machine_gone"`
}

// HandleCreateNodeJoin answers POST /api/v1/station/node-joins: it logs in to the machine once, at once, so that a
// password the machine refuses is said on the form and the node's name is known; then it records the join and runs
// its stages in the background, from the login it made.
func (g *Service) HandleCreateNodeJoin(c *gin.Context) {
	var request createNodeJoinRequest
	if !g.http.DecodeOneJSON(c, maxNodeAdmissionRequestBytes, &request, false) {
		return
	}
	password, sudoPassword := []byte(request.Password), []byte(request.SudoPassword)
	var machine provisioning.Machine
	started := false
	defer func() {
		if !started {
			clear(password)
			clear(sudoPassword)
			if machine != nil {
				_ = machine.Close()
			}
		}
	}()
	portProvided := request.Port != 0
	if request.Port == 0 {
		request.Port = 22
	}
	request.TunnelEndpoint = strings.TrimSpace(request.TunnelEndpoint)
	if problem := nodeJoinRequestProblem(request, password, sudoPassword); problem != "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": problem})
		return
	}
	namespace, err := g.http.StationNamespace(c, request.ClusterID)
	if err != nil {
		return
	}
	var candidate *stationv1alpha1.Machine
	if request.MachineName != "" {
		if candidate = g.scannedCandidate(c, &request, portProvided); candidate == nil {
			return
		}
	}
	request.MachineType = "Server"
	var hostKey string
	if machine, hostKey = g.loginNodeJoin(c, &request, password, sudoPassword); machine == nil {
		return
	}
	j := g.recordNodeJoin(c, request, candidate, hostKey)
	if j == nil {
		return
	}
	started = g.newNodeJoinRun(j.Name, namespace, password, sudoPassword, machine).start(c.Request.Context(), joinStages[0])
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusCreated, gin.H{"data": j})
}

// recordNodeJoin writes the NodeJoin of the request, with every stage pending, and claims its scanned Machine. It
// answers nil, having responded, when the join cannot be recorded.
func (g *Service) recordNodeJoin(c *gin.Context, request createNodeJoinRequest, candidate *stationv1alpha1.Machine, hostKey string) *rlarkv1alpha1.NodeJoin {
	ctx := c.Request.Context()
	name := NodeJoinName(request.ClusterID, request.NodeName)
	if len(validation.IsDNS1123Subdomain(request.NodeName)) > 0 || len(validation.IsDNS1123Subdomain(name)) > 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "node_name must be a DNS subdomain", "reason": "NodeName"})
		return nil
	}
	if !g.replaceEarlierJoin(c, name, request) {
		return nil
	}
	join := &rlarkv1alpha1.NodeJoin{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{nodeJoinClusterLabel: request.ClusterID}, Annotations: nodeJoinAnnotations(request, hostKey)},
		Spec: rlarkv1alpha1.NodeJoinSpec{
			ClusterID: request.ClusterID, NodeName: request.NodeName, RequestedBy: g.http.Actor(c),
			Machine: rlarkv1alpha1.NodeJoinMachine{Address: request.Address, Port: request.Port, User: request.User, TunnelEndpoint: request.TunnelEndpoint},
		},
	}
	if candidate != nil && !g.claimScannedMachine(c, candidate, request, join) {
		return nil
	}
	client := g.kubeClient.RlinfV1alpha1().NodeJoins()
	j, err := client.Create(ctx, join, metav1.CreateOptions{})
	if err != nil {
		_ = g.clearNodeJoinMachineAdmission(ctx, join)
		g.http.RespondKubeError(c, "create node join: "+err.Error(), err)
		return nil
	}
	j.Status = newJoinStatus(hostKey)
	written, err := client.UpdateStatus(ctx, j, metav1.UpdateOptions{})
	if err != nil {
		_ = g.clearNodeJoinMachineAdmission(ctx, join)
		_ = client.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &j.UID, ResourceVersion: &j.ResourceVersion}})
		g.http.RespondKubeError(c, "write the node join's status: "+err.Error(), err)
		return nil
	}
	return written
}

// loginNodeJoin logs in to the request's machine, within a minute, and names its node after its host when the
// request names none. It answers a nil Machine, having responded, when the login or the name fails.
func (g *Service) loginNodeJoin(c *gin.Context, request *createNodeJoinRequest, password, sudoPassword []byte) (provisioning.Machine, string) {
	login, cancel := context.WithTimeout(c.Request.Context(), time.Minute)
	defer cancel()
	probe := &rlarkv1alpha1.NodeJoin{ObjectMeta: metav1.ObjectMeta{Annotations: nodeJoinAnnotations(*request, request.HostKey)}, Spec: rlarkv1alpha1.NodeJoinSpec{Machine: rlarkv1alpha1.NodeJoinMachine{Address: request.Address, Port: request.Port, User: request.User}}}
	machine, hostKey, err := g.dialNodeJoinMachine(login, probe, password, sudoPassword)
	var failure *nodessh.Error
	switch {
	case errors.As(err, &failure):
		c.JSON(loginRefusedStatus(failure.Reason), gin.H{"error": failure.Err.Error(), "reason": failure.Reason})
		return nil, ""
	case err != nil:
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return nil, ""
	}
	if request.NodeName == "" {
		name, err := machine.Run(login, "hostname", nil, nil)
		if request.NodeName = nodeNameOfHost(name); err != nil || request.NodeName == "" {
			_ = machine.Close()
			c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("the machine's host name %q is no node name; give one", strings.TrimSpace(name)), "reason": "NodeName"})
			return nil, ""
		}
	}
	return machine, hostKey
}

// replaceEarlierJoin deletes an earlier join of the node that succeeded, and refuses one that is left or another
// join running on the same machine. It answers false, having responded, when the join cannot start.
func (g *Service) replaceEarlierJoin(c *gin.Context, name string, request createNodeJoinRequest) bool {
	ctx := c.Request.Context()
	client := g.kubeClient.RlinfV1alpha1().NodeJoins()
	joins, err := client.List(ctx, metav1.ListOptions{})
	if err != nil {
		g.http.RespondKubeError(c, "list node joins: "+err.Error(), err)
		return false
	}
	for _, other := range joins.Items {
		switch {
		case other.Name == name && other.Status.Phase == rlarkv1alpha1.ClusterProvisionSucceeded:
			if err := client.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &other.UID, ResourceVersion: &other.ResourceVersion}}); err != nil && !apierrors.IsNotFound(err) {
				g.http.RespondKubeError(c, "delete the earlier join: "+err.Error(), err)
				return false
			}
		case other.Name == name:
			c.JSON(http.StatusConflict, gin.H{"error": fmt.Sprintf("an earlier join of %s is left (%s, at stage %s): retry it, or clear it and start over", request.NodeName, other.Status.Phase, other.Status.Stage)})
			return false
		case other.Status.Phase == rlarkv1alpha1.ClusterProvisionRunning && other.Spec.Machine.Address == request.Address && other.Spec.Machine.Port == request.Port:
			c.JSON(http.StatusConflict, gin.H{"error": fmt.Sprintf("the join %s runs on %s:%d now", other.Name, request.Address, request.Port)})
			return false
		}
	}
	return true
}

// nodeJoinRequestProblem says what of a join request is invalid, if anything.
func nodeJoinRequestProblem(request createNodeJoinRequest, password, sudoPassword []byte) string {
	switch {
	case request.ClusterID == "":
		return "cluster_id is required"
	case request.Address == "" || net.ParseIP(request.Address) == nil && len(validation.IsDNS1123Subdomain(request.Address)) > 0:
		return "address must be an IP address or host name"
	case request.Port < 1 || request.Port > 65535:
		return "port must be 1-65535"
	case request.User == "" || len(request.User) > 64 || strings.ContainsAny(request.User, " \t\r\n\x00'\"\\$`"):
		return "user is required: at most 64 characters, without blanks, quotes, \\, $ or `"
	case len(password) == 0 || len(password) > 4096 || len(sudoPassword) > 4096:
		return "password is required, and a password is at most 4096 bytes"
	case request.TunnelEndpoint != "" && !provisioning.ValidTunnelEndpoint(request.TunnelEndpoint):
		return "tunnel_endpoint must be an IPv4 ip:port"
	case request.MachineName == "" && request.MachineType != "" && request.MachineType != "Server":
		return "NodeJoin only accepts Server machines"
	}
	for key, value := range request.Labels {
		if len(validation.IsQualifiedName(key)) > 0 || len(validation.IsValidLabelValue(value)) > 0 {
			return "labels must be valid Kubernetes labels"
		}
	}
	return ""
}

// scannedEntry is what discovery recorded of a scanned Machine: how it is logged in to, and where it stands.
type scannedEntry struct {
	address, hostKey, algorithm, site string
	port                              int32
	admitted                          bool
}

func scannedEntryOf(machine *stationv1alpha1.Machine) scannedEntry {
	entry := machine.Status.Entry
	return scannedEntry{address: entry.Address, hostKey: entry.HostKeyFingerprint, algorithm: entry.HostKeyAlgorithm, site: machine.Spec.Site,
		port: entry.Port, admitted: machine.Spec.Admit != nil}
}

// scannedCandidate reads the scanned Machine the request names and takes its address, port and host key, which the
// request may only repeat. It answers nil, having responded, when the Machine cannot be joined.
func (g *Service) scannedCandidate(c *gin.Context, request *createNodeJoinRequest, portProvided bool) *stationv1alpha1.Machine {
	candidate, err := g.readMachine(c.Request.Context(), request.MachineName)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "scanned Machine is unavailable"})
		return nil
	}
	entry := scannedEntryOf(candidate)
	problem := ""
	switch {
	case candidate.Status.Phase == "Joined" || candidate.Status.ClusterID != "" || candidate.Status.NodeName != "":
		problem = "scanned Machine is already a joined node"
	case request.MachineType != "" && request.MachineType != "Server" || entry.address == "" || entry.hostKey == "" || entry.algorithm == "" ||
		request.Address != entry.address || portProvided && request.Port != entry.port ||
		request.HostKey != "" && request.HostKey != entry.hostKey || request.HostKeyAlgorithm != "" && request.HostKeyAlgorithm != entry.algorithm:
		problem = "scanned candidate identity changed; refresh discovery and review the host key"
	case entry.admitted:
		problem = "scanned Machine already has an admission"
	}
	if problem != "" {
		c.JSON(http.StatusConflict, gin.H{"error": problem})
		return nil
	}
	request.Address, request.Port, request.HostKey, request.HostKeyAlgorithm = entry.address, entry.port, entry.hostKey, entry.algorithm
	return candidate
}

// claimScannedMachine records the join's admission on the scanned Machine, if it is still the one the login
// reached, and marks join as its claimant. The patch carries the version read, so a concurrent change refuses it.
func (g *Service) claimScannedMachine(c *gin.Context, candidate *stationv1alpha1.Machine, request createNodeJoinRequest, join *rlarkv1alpha1.NodeJoin) bool {
	ctx := c.Request.Context()
	latest, err := g.readMachine(ctx, candidate.Name)
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "scanned Machine changed before its admission was recorded; refresh and retry"})
		return false
	}
	if latest.UID != candidate.UID || scannedEntryOf(latest) != scannedEntryOf(candidate) {
		c.JSON(http.StatusConflict, gin.H{"error": "scanned candidate identity changed; refresh discovery and review before joining"})
		return false
	}
	claim := uuid.NewString()
	patch, _ := json.Marshal(map[string]interface{}{
		"metadata": map[string]interface{}{"resourceVersion": latest.ResourceVersion, "annotations": map[string]string{nodeJoinMachineClaim: claim}},
		"spec":     map[string]interface{}{"admit": machineAdmissionForServer(request, g.http.Actor(c), time.Now())},
	})
	if _, err := g.stationClient.Resource(stationidentity.MachineGVR).Namespace(machineNamespace).Patch(ctx, latest.Name, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "scanned Machine changed before its admission was recorded; refresh and retry"})
		return false
	}
	join.Labels[nodeJoinMachineAnnotation] = candidate.Name
	join.Annotations[nodeJoinMachineClaim] = claim
	join.Annotations[nodeJoinMachineUID] = string(candidate.UID)
	return true
}

// HandleListNodeJoins answers GET /api/v1/station/node-joins?cluster_id=: the cluster's joins, running ones first,
// then the newest.
func (g *Service) HandleListNodeJoins(c *gin.Context) {
	clusterID := c.Query("cluster_id")
	if clusterID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "cluster_id is required"})
		return
	}
	items, err := NodeJoinsOf(c.Request.Context(), g.kubeClient, clusterID)
	if err != nil {
		g.http.RespondKubeError(c, "list node joins: "+err.Error(), err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// NodeJoinsOf lists a cluster's joins, running ones first and then the newest, and deletes those that succeeded more
// than joinKeptFor ago.
func NodeJoinsOf(ctx context.Context, kubeClient versioned.Interface, clusterID string) ([]rlarkv1alpha1.NodeJoin, error) {
	client := kubeClient.RlinfV1alpha1().NodeJoins()
	list, err := client.List(ctx, metav1.ListOptions{LabelSelector: nodeJoinClusterLabel + "=" + clusterID})
	if err != nil {
		return nil, err
	}
	items := make([]rlarkv1alpha1.NodeJoin, 0, len(list.Items))
	for _, j := range list.Items {
		// A join that succeeded is listed for joinKeptFor after its last stage.
		if j.Status.Phase == rlarkv1alpha1.ClusterProvisionSucceeded && joinExpired(j.Status.Stages) {
			options := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &j.UID, ResourceVersion: &j.ResourceVersion}}
			if err := client.Delete(ctx, j.Name, options); err != nil && !apierrors.IsNotFound(err) {
				return nil, err
			}
			continue
		}
		items = append(items, j)
	}
	slices.SortStableFunc(items, func(a, b rlarkv1alpha1.NodeJoin) int {
		if running := (a.Status.Phase == rlarkv1alpha1.ClusterProvisionRunning); running != (b.Status.Phase == rlarkv1alpha1.ClusterProvisionRunning) {
			if running {
				return -1
			}
			return 1
		}
		return b.CreationTimestamp.Compare(a.CreationTimestamp.Time)
	})
	return items, nil
}

func joinExpired(stages []rlarkv1alpha1.ClusterProvisionStage) bool {
	if len(stages) == 0 {
		return false
	}
	finished := stages[len(stages)-1].FinishedAt
	return finished != nil && !finished.IsZero() && time.Since(finished.Time) > joinKeptFor
}

func (g *Service) HandleGetNodeJoin(c *gin.Context) {
	j, err := g.kubeClient.RlinfV1alpha1().NodeJoins().Get(c.Request.Context(), c.Param("name"), metav1.GetOptions{})
	if err != nil {
		g.http.RespondKubeError(c, "get node join: "+err.Error(), err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"data": j})
}

// HandleRetryNodeJoin answers POST /api/v1/station/node-joins/:name/retry: a join that stopped goes on from its stage.
func (g *Service) HandleRetryNodeJoin(c *gin.Context) {
	var request nodeJoinRequest
	if !g.http.DecodeOneJSON(c, maxNodeAdmissionRequestBytes, &request, false) {
		return
	}
	password := []byte(request.Password)
	sudoPassword := []byte(request.SudoPassword)
	transferred := false
	defer func() {
		if !transferred {
			clear(password)
			clear(sudoPassword)
		}
	}()
	ctx := c.Request.Context()
	client := g.kubeClient.RlinfV1alpha1().NodeJoins()
	j, err := client.Get(ctx, c.Param("name"), metav1.GetOptions{})
	if err != nil {
		g.http.RespondKubeError(c, "get node join: "+err.Error(), err)
		return
	}
	if j.Annotations[nodeJoinCleanupAnnotation] != "" {
		g.http.RespondError(c, http.StatusConflict, g.http.CodeResourceConflict, "the SSH join is being cleared; retry cleanup")
		return
	}
	if j.Status.Phase != rlarkv1alpha1.ClusterProvisionFailed {
		c.JSON(http.StatusConflict, gin.H{"error": "the join of " + j.Spec.NodeName + " is " + string(j.Status.Phase) + ": only a stopped one is retried"})
		return
	}
	if !slices.Contains(joinStages, j.Status.Stage) {
		c.JSON(http.StatusConflict, gin.H{"error": "the recorded node join stage is invalid"})
		return
	}
	namespace, err := g.http.StationNamespace(c, j.Spec.ClusterID)
	if err != nil {
		return
	}
	if user := strings.TrimSpace(request.User); user != "" && user != j.Spec.Machine.User {
		j.Spec.Machine.User = user
		if j, err = client.Update(ctx, j, metav1.UpdateOptions{}); err != nil {
			g.http.RespondKubeError(c, "change the machine's account: "+err.Error(), err)
			return
		}
	}
	if !g.newNodeJoinRun(j.Name, namespace, password, sudoPassword, nil).start(ctx, j.Status.Stage) {
		c.JSON(http.StatusConflict, gin.H{"error": "the join of " + j.Spec.NodeName + " is running"})
		return
	}
	transferred = true
	c.JSON(http.StatusAccepted, gin.H{"data": j})
}

// HandleClearNodeJoin clears owned tunnel state before installation, or
// submits a UID-bound removal for an interrupted installation. Successful
// joins can be removed from history without removing their nodes.
func (g *Service) HandleClearNodeJoin(c *gin.Context) {
	var request nodeJoinRequest
	if !g.http.DecodeOneJSON(c, maxNodeAdmissionRequestBytes, &request, true) {
		return
	}
	password := []byte(request.Password)
	sudoPassword := []byte(request.SudoPassword)
	defer clear(password)
	defer clear(sudoPassword)
	ctx := c.Request.Context()
	j, err := g.kubeClient.RlinfV1alpha1().NodeJoins().Get(ctx, c.Param("name"), metav1.GetOptions{})
	if err != nil {
		g.http.RespondKubeError(c, "get node join: "+err.Error(), err)
		return
	}
	namespace, err := g.http.StationNamespace(c, j.Spec.ClusterID)
	if err != nil {
		return
	}
	if j.Status.Phase == rlarkv1alpha1.ClusterProvisionRunning || !g.nodeJoins.start(j.Name) {
		c.JSON(http.StatusConflict, gin.H{"error": "the join of " + j.Spec.NodeName + " is running"})
		return
	}
	defer g.nodeJoins.end(j.Name)
	if user := strings.TrimSpace(request.User); user != "" {
		j.Spec.Machine.User = user
	}
	missingNodeUID := j.Status.Phase != rlarkv1alpha1.ClusterProvisionSucceeded && installReached(j) && j.Annotations[nodeJoinNodeUID] == ""
	if missingNodeUID && !request.MachineGone && len(password) == 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "the SSH join has no verified original Node UID; provide the SSH password or select machine_gone to abandon the attempt"})
		return
	}
	if request.MachineGone {
		password = nil
	}
	steps, err := g.clearNodeJoin(ctx, namespace, j, missingNodeUID, request.MachineGone, password, sudoPassword, g.http.Actor(c))
	if err != nil {
		status := http.StatusBadGateway
		if apierrors.IsConflict(err) {
			status = http.StatusConflict
		}
		c.JSON(status, gin.H{"error": err.Error(), "steps": steps})
		return
	}
	c.JSON(http.StatusOK, gin.H{"steps": steps})
}

// installReached is whether the join's code may have been redeemed: its install stage ran, or a later one.
func installReached(j *rlarkv1alpha1.NodeJoin) bool {
	return slices.Index(joinStages, j.Status.Stage) >= slices.Index(joinStages, stageInstall) ||
		slices.ContainsFunc(j.Status.Stages, func(s rlarkv1alpha1.ClusterProvisionStage) bool {
			return s.Name == stageInstall && s.State != rlarkv1alpha1.ClusterProvisionStagePending && s.State != rlarkv1alpha1.ClusterProvisionStageSkipped
		})
}

// clearNodeJoin takes away what the join left, as far as it got, and then its record. A join that succeeded leaves
// its node in the cluster: only its record goes (a node is removed on its own page). A join whose installer may have
// run without reporting its Node's UID is cleared without looking a Node up by name.
func (g *Service) clearNodeJoin(ctx context.Context, namespace string, j *rlarkv1alpha1.NodeJoin, missingNodeUID, machineGone bool, password, sudoPassword []byte, actor string) ([]string, error) {
	var steps []string
	var err error
	preserved := false
	switch {
	case j.Status.Phase == rlarkv1alpha1.ClusterProvisionSucceeded:
	case missingNodeUID:
		steps, preserved, err = g.clearJoinWithoutNodeUID(ctx, namespace, j, password, sudoPassword, machineGone)
	case installReached(j):
		steps, err = g.removeJoinedNode(ctx, namespace, j, actor)
	default:
		steps, err = g.clearUnredeemedJoin(ctx, j, password, sudoPassword)
	}
	if err == nil && !preserved {
		if err = g.clearNodeJoinMachineAdmission(ctx, j); err == nil && j.Annotations[nodeJoinMachineClaim] != "" {
			steps = append(steps, "cleared the scanned Machine admission")
		}
	}
	if err != nil {
		return steps, err
	}
	options := metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &j.UID, ResourceVersion: &j.ResourceVersion}}
	if err := g.kubeClient.RlinfV1alpha1().NodeJoins().Delete(ctx, j.Name, options); err != nil && !apierrors.IsNotFound(err) {
		return steps, err
	}
	return append(steps, "deleted the record of this SSH join"), nil
}

// Clear an unverified attempt without ever looking up a native Node by name.
func (g *Service) clearJoinWithoutNodeUID(ctx context.Context, namespace string, j *rlarkv1alpha1.NodeJoin, password, sudoPassword []byte, machineGone bool) ([]string, bool, error) {
	receipt, err := readJoinAdmissionCleanup(j, namespace)
	if err != nil {
		return nil, false, err
	}
	rawAdmission, err := g.stationClient.Resource(stationidentity.NodeAdmissionGVR).Namespace(namespace).Get(ctx, j.Spec.NodeName, metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		if receipt.AdmissionUID == "" && machineGone && j.Status.Facts.AdmissionIssuedAt != nil && j.Status.Facts.DeclaredHub {
			return nil, false, admissionCleanupConflict(j, "issued admission is missing, so the SSH join and its Hub declaration require ownership verification")
		}
	case err != nil:
		return nil, false, err
	default:
		admission, err := fromUnstructured[stationv1alpha1.NodeAdmission](rawAdmission)
		if err != nil {
			return nil, false, err
		}
		if admission.Annotations[stationidentity.SSHJoinUIDAnnotation] != string(j.UID) || !admission.Spec.RedeemedAt.IsZero() || admission.Spec.PublicKey != "" {
			if receipt.AdmissionUID != "" {
				return nil, false, admissionCleanupConflict(j, "an Admission that replaced or consumed the retired code is still present")
			}
			if !machineGone {
				return nil, false, fmt.Errorf("the admission may already belong to a Node; use Site Nodes to inspect it or select machine_gone to clear only the SSH attempt")
			}
			return []string{"Preserved the admission and tunnel because native Node ownership could not be established"}, true, nil
		}
		if err := g.retireJoinAdmission(ctx, j, namespace, admission, receipt); err != nil {
			return nil, false, err
		}
	}
	steps, err := g.clearUnredeemedJoin(ctx, j, password, sudoPassword)
	return steps, false, err
}

// clearUnredeemedJoin takes away what a join left before its code's line ran: the tunnel on the machine, when the
// password is given, and its declaration of the machine as a hub.
func (g *Service) clearUnredeemedJoin(ctx context.Context, j *rlarkv1alpha1.NodeJoin, password, sudoPassword []byte) ([]string, error) {
	var steps []string
	machineTouched := slices.ContainsFunc(j.Status.Stages, func(s rlarkv1alpha1.ClusterProvisionStage) bool {
		return s.Name == stageTunnel && (s.State == rlarkv1alpha1.ClusterProvisionStageDone || s.State == rlarkv1alpha1.ClusterProvisionStageFailed || s.State == rlarkv1alpha1.ClusterProvisionStageRunning)
	})
	switch {
	case machineTouched && len(password) > 0:
		if err := g.clearJoinTunnel(ctx, j, password, sudoPassword); err != nil {
			return steps, fmt.Errorf("remove the tunnel on the machine: %w", err)
		}
		steps = append(steps, "machine "+j.Spec.Machine.Address+": removed the tunnel this join built and RLark's login key; the tunnel key and installer stay on the machine")
	case machineTouched:
		steps = append(steps, "machine "+j.Spec.Machine.Address+" untouched (no password, or gone): its tunnel service is still there")
	case len(password) > 0:
		if err := g.forgetJoinLoginKey(ctx, j, password, sudoPassword); err != nil {
			return steps, err
		}
		steps = append(steps, "machine "+j.Spec.Machine.Address+": removed RLark's login key; the join had built no tunnel on it, and its installer stays")
	default:
		steps = append(steps, "machine "+j.Spec.Machine.Address+" untouched (no password, or gone): the join had built no tunnel on it; RLark's login key may be in root's authorized_keys")
	}
	if !j.Status.Facts.DeclaredHub {
		return steps, nil
	}
	facts := j.Status.Facts
	err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
		network, err := g.siteNetwork(ctx)
		if err != nil {
			return err
		}
		provisioning.RemoveNode(network, j.Spec.ClusterID, j.Spec.NodeName, facts.PublicKey, facts.TunnelAddress)
		_, err = g.updateSiteNetwork(ctx, network)
		return err
	})
	if err != nil {
		return steps, fmt.Errorf("take the machine's hub declaration out of the SiteNetwork: %w", err)
	}
	return append(steps, fmt.Sprintf("SiteNetwork: removed the hub declaration of %s (tunnel address %s released)", j.Spec.NodeName, facts.TunnelAddress)), nil
}

// forgetJoinLoginKey takes RLark's login key off the machine of a join that built nothing else there.
func (g *Service) forgetJoinLoginKey(ctx context.Context, j *rlarkv1alpha1.NodeJoin, password, sudoPassword []byte) error {
	machine, _, err := g.dialNodeJoinMachine(ctx, j, password, sudoPassword)
	if err != nil {
		return fmt.Errorf("log in to %s@%s: %w", j.Spec.Machine.User, j.Spec.Machine.Address, err)
	}
	defer func() { _ = machine.Close() }()
	return provisioning.ForgetLoginKey(ctx, machine)
}

// clearJoinTunnel runs clear-join-tunnel on the machine. A worker left there is reset only once the member's API shows
// its Node absent; a host with no marker is one joined before the marker existed (authorizeLegacyTunnel).
func (g *Service) clearJoinTunnel(ctx context.Context, j *rlarkv1alpha1.NodeJoin, password, sudoPassword []byte) error {
	machine, _, err := g.dialNodeJoinMachine(ctx, j, password, sudoPassword)
	if err != nil {
		return fmt.Errorf("log in to %s@%s: %w", j.Spec.Machine.User, j.Spec.Machine.Address, err)
	}
	defer func() { _ = machine.Close() }()
	params := hostScriptParams{Owner: string(j.UID), Identity: j.Spec.ClusterID + "/" + j.Spec.NodeName}
	// A removal begun on the machine goes to its end, also when the administrator's browser leaves.
	script := context.WithoutCancel(ctx)
	out, err := machine.Run(script, hostScript("clear-join-tunnel", params), nil, nil)
	if err != nil && hasHostReason(out, "worker_credentials") {
		if j.Status.HostKey == "" {
			return errors.New("the SSH host fingerprint is required before resetting a worker")
		}
		if err := g.confirmNativeNodeAbsent(ctx, j); err != nil {
			return err
		}
		params.ResetWorker = true
		out, err = machine.Run(script, hostScript("clear-join-tunnel", params), nil, nil)
	}
	if err != nil && hasHostReason(out, "ownership_missing") {
		if params, err = g.authorizeLegacyTunnel(ctx, machine, j); err != nil {
			return err
		}
		_, err = machine.Run(script, hostScript("clear-legacy-tunnel", params), nil, nil)
	}
	if err != nil {
		return err
	}
	return provisioning.ForgetLoginKey(ctx, machine)
}

// removeJoinedNode submits a repeatable removal of the native Node recorded by the installer.
func (g *Service) removeJoinedNode(ctx context.Context, namespace string, j *rlarkv1alpha1.NodeJoin, actor string) ([]string, error) {
	uid := j.Annotations[nodeJoinNodeUID]
	requestID := "clear-" + string(j.UID)
	name := stationidentity.NodeOperationName(j.Spec.ClusterID, requestID)
	operation, err := toUnstructured(&stationv1alpha1.NodeOperation{
		TypeMeta: metav1.TypeMeta{APIVersion: stationv1alpha1.GroupVersion.String(), Kind: "NodeOperation"},
		ObjectMeta: metav1.ObjectMeta{
			Name:        name,
			Namespace:   namespace,
			Annotations: map[string]string{stationidentity.SSHJoinUIDAnnotation: string(j.UID)},
		},
		Spec: stationv1alpha1.NodeOperationSpec{
			RequestID: requestID, Action: "Remove", ClusterID: j.Spec.ClusterID,
			NodeName: j.Spec.NodeName, NodeUID: uid, RequestedBy: actor,
		},
	})
	if err != nil {
		return nil, err
	}
	resource := g.stationClient.Resource(stationidentity.NodeOperationGVR).Namespace(namespace)
	// The request ID is the join's own, so an existing removal of it is this one's when it carries the join's UID.
	if _, err := resource.Create(ctx, operation, metav1.CreateOptions{}); apierrors.IsAlreadyExists(err) {
		current, err := resource.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		if current.GetDeletionTimestamp() != nil || current.GetAnnotations()[stationidentity.SSHJoinUIDAnnotation] != string(j.UID) {
			return nil, fmt.Errorf("the existing removal does not belong to this SSH join")
		}
	} else if err != nil {
		return nil, fmt.Errorf("submit the removal of node %s: %w", j.Spec.NodeName, err)
	}
	return []string{fmt.Sprintf("submitted the removal of node %s (UID %s, operation %s)", j.Spec.NodeName, uid, name)}, nil
}
