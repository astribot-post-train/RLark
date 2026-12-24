package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/util/retry"
	"k8s.io/utils/ptr"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// The passwords every machine of a NodeClass has are values of job secrets:
// the class names each by secret and key (access.entry.password,
// access.node.password, access.node.sudoPassword) and station-controller
// reads them where it logs in. The node's passwords are entered here, by an
// administrator, once for the class. What is entered is never answered: a
// read says whether a value is there, and who entered it when.

// nodeClassPasswordsSetAnnotation says, on the NodeClass, who entered the
// node's passwords and when. Writing it is also what has station-controller
// look at the class's machines anew.
const nodeClassPasswordsSetAnnotation = "station.rlark.io/node-passwords-set"

type setNodeClassAccessRequest struct {
	NodePassword string `json:"node_password"`
	// SudoPassword is given where the node's sudo asks for another password.
	SudoPassword string `json:"sudo_password,omitempty"`
}

func (r setNodeClassAccessRequest) validate() error {
	for _, value := range []string{r.NodePassword, r.SudoPassword} {
		if len(value) > 256 || strings.ContainsAny(value, "\r\n\x00") {
			return errors.New("a password is one line of at most 256 characters")
		}
	}
	if r.NodePassword == "" {
		return errors.New("node_password is required")
	}
	return nil
}

// jobSecretValues are the values of a job secret, none of one that does not exist.
func (g *Gateway) jobSecretValues(ctx context.Context, name string) (map[string]string, error) {
	declaration, err := g.rawClient.CoreV1().Secrets(g.managementNamespace()).Get(ctx, jobSecretReplicationName(name), metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	stored, err := readJobSecret(declaration)
	return stored.Data, err
}

// nodeClassAccessOf reads which passwords of a class are there. ok is false
// for a class that declares no access.
func (g *Gateway) nodeClassAccessOf(ctx context.Context, class *stationv1alpha1.NodeClass) (access stations.MachineClassAccess, ok bool, err error) {
	if class.Spec.Access == nil {
		return access, false, nil
	}
	entry, node := class.Spec.Access.Entry.Password, class.Spec.Access.Node.Password
	sudo := ptr.Deref(class.Spec.Access.Node.SudoPassword, stationv1alpha1.SecretValue{})
	if entry.Secret == "" {
		access.Entry.Key = entry.Key
		return access, false, nil
	}
	values := map[string]map[string]string{}
	for _, secret := range []string{entry.Secret, node.Secret, sudo.Secret} {
		if _, read := values[secret]; read || secret == "" {
			continue
		}
		if values[secret], err = g.jobSecretValues(ctx, secret); err != nil {
			return access, false, err
		}
	}
	password := func(ref stationv1alpha1.SecretValue) stations.MachineClassPassword {
		return stations.MachineClassPassword{Secret: ref.Secret, Key: ref.Key, Configured: values[ref.Secret][ref.Key] != ""}
	}
	var set struct{ By, At string }
	_ = json.Unmarshal([]byte(class.Annotations[nodeClassPasswordsSetAnnotation]), &set)
	enteredHere := func(ref stationv1alpha1.SecretValue) stations.MachineClassPassword {
		read := password(ref)
		if read.Configured {
			read.SetBy, read.SetAt = set.By, set.At
		}
		return read
	}
	access.Entry, access.Node = password(entry), enteredHere(node)
	if sudo.Secret != "" {
		access.Sudo = ptr.To(enteredHere(sudo))
	}
	return access, true, nil
}

// existingNodeClass is the NodeClass the request names. On failure it has answered.
func (g *Gateway) existingNodeClass(c *gin.Context) (*stationv1alpha1.NodeClass, dynamic.ResourceInterface, bool) {
	classes := g.stationClient.Resource(stationidentity.NodeClassGVR)
	class, err := getTyped[stationv1alpha1.NodeClass](c.Request.Context(), classes, c.Param("name"))
	if apierrors.IsNotFound(err) {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "no such NodeClass")
		return nil, nil, false
	}
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "NodeClass request failed")
		return nil, nil, false
	}
	return &class, classes, true
}

// handleGetNodeClassAccess answers GET /api/v1/station/node-classes/{name}/access.
func (g *Gateway) handleGetNodeClassAccess(c *gin.Context) {
	class, _, ok := g.existingNodeClass(c)
	if !ok {
		return
	}
	access, declared, err := g.nodeClassAccessOf(c.Request.Context(), class)
	if err != nil {
		log.FromContext(c.Request.Context()).Error(err, "read the passwords of a NodeClass", "class", class.Name)
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "secret request failed")
		return
	}
	if !declared {
		respondError(c, http.StatusConflict, CodeResourceConflict, "the NodeClass declares no access")
		return
	}
	c.JSON(http.StatusOK, access)
}

// handleSetNodeClassAccess answers PUT /api/v1/station/node-classes/{name}/access:
// the password of the computers of the class and, where sudo asks for
// another, that one. Each becomes the value the class names, in a job secret
// that exists; the secret's other values stay as they are. The sudo password
// of a class that names none is kept beside the node's password, and the
// class then names it.
func (g *Gateway) handleSetNodeClassAccess(c *gin.Context) {
	var request setNodeClassAccessRequest
	if !decodeOneJSON(c, maxNodeAdmissionRequestBytes, &request, false) {
		return
	}
	if err := request.validate(); err != nil {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, err.Error())
		return
	}
	class, classes, ok := g.existingNodeClass(c)
	if !ok {
		return
	}
	if class.Spec.Access == nil || class.Spec.Access.Node.Password.Secret == "" {
		respondError(c, http.StatusConflict, CodeResourceConflict, "the NodeClass declares no access")
		return
	}
	ctx, name, actor := c.Request.Context(), class.Name, c.GetString(authSubjectKey)
	writes, patch := nodePasswordWrites(class.Spec.Access.Node, request)
	if missing, err := g.storeNodeClassPasswords(ctx, name, actor, writes); missing != "" {
		respondError(c, http.StatusConflict, CodeResourceConflict, "secret "+missing+", which the NodeClass names, does not exist; create it with the entry device's password first")
		return
	} else if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "secret request failed")
		return
	}
	set, _ := json.Marshal(map[string]string{"by": actor, "at": time.Now().UTC().Format(time.RFC3339)})
	patch["metadata"] = map[string]any{"annotations": map[string]any{nodeClassPasswordsSetAnnotation: string(set)}}
	body, _ := json.Marshal(patch)
	patched, err := classes.Patch(ctx, name, types.MergePatchType, body, metav1.PatchOptions{})
	if err != nil {
		log.FromContext(ctx).Error(err, "record who entered the passwords of a NodeClass", "class", name)
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "NodeClass request failed")
		return
	}
	updated, err := fromUnstructured[stationv1alpha1.NodeClass](patched)
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "NodeClass request failed")
		return
	}
	access, _, err := g.nodeClassAccessOf(ctx, &updated)
	if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "secret request failed")
		return
	}
	c.JSON(http.StatusOK, access)
}

// nodePasswordWrites are the values to store, by secret and key, and the patch that has the class name its sudo
// password where it named none.
func nodePasswordWrites(host stationv1alpha1.NodeClassHost, request setNodeClassAccessRequest) (writes map[string]map[string]string, patch map[string]any) {
	node, sudo := host.Password, ptr.Deref(host.SudoPassword, stationv1alpha1.SecretValue{})
	writes = map[string]map[string]string{node.Secret: {node.Key: request.NodePassword}}
	patch = map[string]any{}
	if request.SudoPassword == "" {
		return writes, patch
	}
	if sudo.Secret == "" {
		sudo = stationv1alpha1.SecretValue{Secret: node.Secret, Key: node.Key + "_sudo"}
		patch["spec"] = map[string]any{"access": map[string]any{"node": map[string]any{"sudoPassword": sudo}}}
	}
	if writes[sudo.Secret] == nil {
		writes[sudo.Secret] = map[string]string{}
	}
	writes[sudo.Secret][sudo.Key] = request.SudoPassword
	return writes, patch
}

// storeNodeClassPasswords writes the values into the job secrets that exist, by secret and key, leaving their other
// values as they are. missing is a secret that does not exist.
func (g *Gateway) storeNodeClassPasswords(ctx context.Context, class, actor string, writes map[string]map[string]string) (missing string, err error) {
	for secret, values := range writes {
		err := retry.RetryOnConflict(retry.DefaultRetry, func() error {
			declaration, err := g.rawClient.CoreV1().Secrets(g.managementNamespace()).Get(ctx, jobSecretReplicationName(secret), metav1.GetOptions{})
			if err != nil {
				return err
			}
			stored, err := readJobSecret(declaration)
			if err != nil {
				return err
			}
			maps.Copy(stored.Data, values)
			return replaceJobSecret(ctx, g.rawClient, declaration, stored)
		})
		if apierrors.IsNotFound(err) {
			return secret, nil
		}
		if err != nil {
			log.FromContext(ctx).Error(err, "write the passwords of a NodeClass", "class", class, "secret", secret)
			return "", err
		}
		log.FromContext(ctx).WithName("audit").Info("node class access", "action", "set", "actor", actor, "class", class, "secret", secret,
			"keys", strings.Join(slices.Collect(maps.Keys(values)), ","))
	}
	return "", nil
}
