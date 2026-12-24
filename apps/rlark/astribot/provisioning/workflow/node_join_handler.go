package workflow

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"

	"github.com/gin-gonic/gin"
	"github.com/rlinf/rlark/api/kubeclients/clientset/versioned"
	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/nodessh"
	"github.com/rlinf/rlark/apps/rlark/astribot/provisioning"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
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
	ctx := c.Request.Context()
	var candidate *stationv1alpha1.Machine
	if request.MachineName != "" {
		if candidate, err = g.scannedCandidate(ctx, &request, portProvided); err != nil {
			g.respondJoinError(c, err)
			return
		}
	}
	var hostKey string
	if machine, hostKey, err = g.loginNodeJoin(ctx, &request, password, sudoPassword); err != nil {
		g.respondJoinError(c, err)
		return
	}
	j, err := g.recordNodeJoin(ctx, g.http.Actor(c), request, candidate, hostKey)
	if err != nil {
		g.respondJoinError(c, err)
		return
	}
	started = g.newNodeJoinRun(j.Name, namespace, password, sudoPassword, machine).start(ctx, joinStages[0])
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusCreated, gin.H{"data": j})
}

// recordNodeJoin writes the NodeJoin of the request, with every stage pending, and claims its scanned Machine.
func (g *Service) recordNodeJoin(ctx context.Context, actor string, request createNodeJoinRequest, candidate *stationv1alpha1.Machine, hostKey string) (*rlarkv1alpha1.NodeJoin, error) {
	name := NodeJoinName(request.ClusterID, request.NodeName)
	if len(validation.IsDNS1123Subdomain(request.NodeName)) > 0 || len(validation.IsDNS1123Subdomain(name)) > 0 {
		return nil, &refusal{http.StatusBadRequest, "NodeName", "node_name must be a DNS subdomain"}
	}
	if err := g.replaceEarlierJoin(ctx, name, request); err != nil {
		return nil, err
	}
	join := &rlarkv1alpha1.NodeJoin{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{nodeJoinClusterLabel: request.ClusterID}, Annotations: nodeJoinAnnotations(request, hostKey)},
		Spec: rlarkv1alpha1.NodeJoinSpec{
			ClusterID: request.ClusterID, NodeName: request.NodeName, RequestedBy: actor,
			Machine: rlarkv1alpha1.NodeJoinMachine{Address: request.Address, Port: request.Port, User: request.User, TunnelEndpoint: request.TunnelEndpoint},
		},
	}
	if candidate != nil {
		if err := g.claimScannedMachine(ctx, candidate, request, join); err != nil {
			return nil, err
		}
	}
	client := g.kubeClient.RlinfV1alpha1().NodeJoins()
	j, err := client.Create(ctx, join, metav1.CreateOptions{})
	if err != nil {
		_ = g.clearNodeJoinMachineAdmission(ctx, join)
		return nil, fmt.Errorf("create node join: %w", err)
	}
	j.Status = newJoinStatus(hostKey)
	written, err := client.UpdateStatus(ctx, j, metav1.UpdateOptions{})
	if err != nil {
		_ = g.clearNodeJoinMachineAdmission(ctx, join)
		_ = client.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &j.UID, ResourceVersion: &j.ResourceVersion}})
		return nil, fmt.Errorf("write the node join's status: %w", err)
	}
	return written, nil
}

// loginNodeJoin logs in to the request's machine, within a minute, and names its node after its host when the
// request names none. It answers the host key the machine showed.
func (g *Service) loginNodeJoin(ctx context.Context, request *createNodeJoinRequest, password, sudoPassword []byte) (provisioning.Machine, string, error) {
	login, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	probe := &rlarkv1alpha1.NodeJoin{ObjectMeta: metav1.ObjectMeta{Annotations: nodeJoinAnnotations(*request, request.HostKey)}, Spec: rlarkv1alpha1.NodeJoinSpec{Machine: rlarkv1alpha1.NodeJoinMachine{Address: request.Address, Port: request.Port, User: request.User}}}
	machine, hostKey, err := g.dialNodeJoinMachine(login, probe, password, sudoPassword)
	var failure *nodessh.Error
	switch {
	case errors.As(err, &failure):
		return nil, "", &refusal{loginRefusedStatus(failure.Reason), failure.Reason, failure.Err.Error()}
	case err != nil:
		return nil, "", &refusal{status: http.StatusBadGateway, message: err.Error()}
	case request.NodeName != "":
		return machine, hostKey, nil
	}
	name, err := machine.Run(login, "hostname", nil, nil)
	if request.NodeName = nodeNameOfHost(name); err != nil || request.NodeName == "" {
		_ = machine.Close()
		return nil, "", &refusal{http.StatusBadRequest, "NodeName", fmt.Sprintf("the machine's host name %q is no node name; give one", strings.TrimSpace(name))}
	}
	return machine, hostKey, nil
}

// loginRefusedStatus is the answer to a refused login or sudo: 422 for a password the machine refuses (not 401,
// which would end the console's own login).
func loginRefusedStatus(reason string) int {
	switch reason {
	case nodessh.Unreachable, nodeJoinRelayUnavailable, nodessh.RelayRejected:
		return http.StatusBadGateway
	case nodessh.LoginRejected:
		return http.StatusUnprocessableEntity
	}
	return http.StatusForbidden
}

var notInNodeName = regexp.MustCompile(`[^a-z0-9.-]+`)

// nodeNameOfHost is the node name a machine's host name gives: lower case, what a node name cannot hold made a dash.
func nodeNameOfHost(hostname string) string {
	return strings.Trim(notInNodeName.ReplaceAllString(strings.ToLower(strings.TrimSpace(hostname)), "-"), "-.")
}

// replaceEarlierJoin deletes an earlier join of the node that succeeded, and refuses one that is left or another
// join running on the same machine.
func (g *Service) replaceEarlierJoin(ctx context.Context, name string, request createNodeJoinRequest) error {
	client := g.kubeClient.RlinfV1alpha1().NodeJoins()
	joins, err := client.List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("list node joins: %w", err)
	}
	for _, other := range joins.Items {
		sameMachine := other.Spec.Machine.Address == request.Address && other.Spec.Machine.Port == request.Port
		switch {
		case other.Name == name && other.Status.Phase == rlarkv1alpha1.ClusterProvisionSucceeded:
			if err := client.Delete(ctx, name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &other.UID, ResourceVersion: &other.ResourceVersion}}); err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("delete the earlier join: %w", err)
			}
		case other.Name == name:
			return joinConflict(fmt.Sprintf("an earlier join of %s is left (%s, at stage %s): retry it, or clear it and start over", request.NodeName, other.Status.Phase, other.Status.Stage))
		case other.Status.Phase == rlarkv1alpha1.ClusterProvisionRunning && sameMachine:
			return joinConflict(fmt.Sprintf("the join %s runs on %s:%d now", other.Name, request.Address, request.Port))
		}
	}
	return nil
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
	case request.MachineName == "" && request.MachineType != "" && request.MachineType != nodeJoinServer:
		return "NodeJoin only accepts Server machines"
	}
	for key, value := range request.Labels {
		if len(validation.IsQualifiedName(key)) > 0 || len(validation.IsValidLabelValue(value)) > 0 {
			return "labels must be valid Kubernetes labels"
		}
	}
	return ""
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

// joinExpired is whether the join's last stage ended more than joinKeptFor ago.
func joinExpired(stages []rlarkv1alpha1.ClusterProvisionStage) bool {
	finished := stageOf(stages, joinStages[len(joinStages)-1]).FinishedAt
	return finished != nil && time.Since(finished.Time) > joinKeptFor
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
	if lacksNodeUID(j) && !request.MachineGone && len(password) == 0 {
		c.JSON(http.StatusConflict, gin.H{"error": "the SSH join has no verified original Node UID; provide the SSH password or select machine_gone to abandon the attempt"})
		return
	}
	run := &joinClear{g: g, j: j, namespace: namespace, actor: g.http.Actor(c), password: password, sudoPassword: sudoPassword, machineGone: request.MachineGone}
	if err := run.run(ctx); err != nil {
		status := http.StatusBadGateway
		if apierrors.IsConflict(err) {
			status = http.StatusConflict
		}
		c.JSON(status, gin.H{"error": err.Error(), "steps": run.steps})
		return
	}
	c.JSON(http.StatusOK, gin.H{"steps": run.steps})
}
