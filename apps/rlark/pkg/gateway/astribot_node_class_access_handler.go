package gateway

import (
	"context"
	"encoding/json"
	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/util/retry"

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

// nodeClassPassword is one password of a class as an administrator reads it.
type nodeClassPassword struct {
	Secret     string `json:"secret"`
	Key        string `json:"key"`
	Configured bool   `json:"configured"`
	SetBy      string `json:"set_by,omitempty"`
	SetAt      string `json:"set_at,omitempty"`
}

type nodeClassAccess struct {
	// Entry is the entry device's password, entered with its secret.
	Entry nodeClassPassword `json:"entry"`
	// Node is the password of the computer that becomes the node.
	Node nodeClassPassword `json:"node"`
	// Sudo is there where the class names another password for sudo.
	Sudo *nodeClassPassword `json:"sudo,omitempty"`
}

type setNodeClassAccessRequest struct {
	NodePassword string `json:"node_password"`
	// SudoPassword is given where the node's sudo asks for another password.
	SudoPassword string `json:"sudo_password,omitempty"`
}

// nodeClassAccessOf reads which passwords of a class are there. ok is false
// for a class that declares no access.
func (g *Gateway) nodeClassAccessOf(ctx context.Context, class *stationv1alpha1.NodeClass) (access nodeClassAccess, ok bool, err error) {
	if class.Spec.Access == nil {
		return access, false, nil
	}
	secrets := map[string]map[string]string{}
	password := func(ref stationv1alpha1.SecretValue) (nodeClassPassword, error) {
		read := nodeClassPassword{Secret: ref.Secret, Key: ref.Key}
		if read.Secret == "" {
			return read, nil
		}
		if _, known := secrets[read.Secret]; !known {
			declaration, err := g.rawClient.CoreV1().Secrets(g.managementNamespace()).Get(ctx, jobSecretReplicationName(read.Secret), metav1.GetOptions{})
			if err != nil && !apierrors.IsNotFound(err) {
				return read, err
			}
			secrets[read.Secret] = nil
			if err == nil {
				request, err := readJobSecret(declaration)
				if err != nil {
					return read, err
				}
				secrets[read.Secret] = request.Data
			}
		}
		read.Configured = secrets[read.Secret][read.Key] != ""
		return read, nil
	}
	if access.Entry, err = password(class.Spec.Access.Entry.Password); err != nil || access.Entry.Secret == "" {
		return access, false, err
	}
	if access.Node, err = password(class.Spec.Access.Node.Password); err != nil {
		return access, false, err
	}
	var sudoRef stationv1alpha1.SecretValue
	if class.Spec.Access.Node.SudoPassword != nil {
		sudoRef = *class.Spec.Access.Node.SudoPassword
	}
	sudo, err := password(sudoRef)
	if err != nil {
		return access, false, err
	}
	var set struct{ By, At string }
	_ = json.Unmarshal([]byte(class.Annotations[nodeClassPasswordsSetAnnotation]), &set)
	if access.Node.Configured {
		access.Node.SetBy, access.Node.SetAt = set.By, set.At
	}
	if sudo.Secret != "" {
		if sudo.Configured {
			sudo.SetBy, sudo.SetAt = set.By, set.At
		}
		access.Sudo = &sudo
	}
	return access, true, nil
}

// handleGetNodeClassAccess answers GET /api/v1/station/node-classes/{name}/access.
func (g *Gateway) handleGetNodeClassAccess(c *gin.Context) {
	class, err := getTyped[stationv1alpha1.NodeClass](c.Request.Context(), g.stationClient.Resource(stationidentity.NodeClassGVR), c.Param("name"))
	if apierrors.IsNotFound(err) {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "no such NodeClass")
		return
	} else if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "NodeClass request failed")
		return
	}
	access, declared, err := g.nodeClassAccessOf(c.Request.Context(), &class)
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
	for _, value := range []string{request.NodePassword, request.SudoPassword} {
		if len(value) > 256 || strings.ContainsAny(value, "\r\n\x00") {
			respondError(c, http.StatusBadRequest, CodeInvalidRequest, "a password is one line of at most 256 characters")
			return
		}
	}
	if request.NodePassword == "" {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "node_password is required")
		return
	}
	ctx, name, actor := c.Request.Context(), c.Param("name"), c.GetString(authSubjectKey)
	classes := g.stationClient.Resource(stationidentity.NodeClassGVR)
	class, err := getTyped[stationv1alpha1.NodeClass](ctx, classes, name)
	if apierrors.IsNotFound(err) {
		respondError(c, http.StatusNotFound, CodeResourceNotFound, "no such NodeClass")
		return
	} else if err != nil {
		respondError(c, http.StatusBadGateway, CodeUpstreamUnavailable, "NodeClass request failed")
		return
	}
	if class.Spec.Access == nil || class.Spec.Access.Node.Password.Secret == "" {
		respondError(c, http.StatusConflict, CodeResourceConflict, "the NodeClass declares no access")
		return
	}
	node := class.Spec.Access.Node.Password
	writes := map[string]map[string]string{node.Secret: {node.Key: request.NodePassword}}
	patch := map[string]any{}
	if request.SudoPassword != "" {
		var sudo stationv1alpha1.SecretValue
		if class.Spec.Access.Node.SudoPassword != nil {
			sudo = *class.Spec.Access.Node.SudoPassword
		}
		if sudo.Secret == "" {
			sudo = stationv1alpha1.SecretValue{Secret: node.Secret, Key: node.Key + "_sudo"}
			patch["spec"] = map[string]any{"access": map[string]any{"node": map[string]any{"sudoPassword": sudo}}}
		}
		if writes[sudo.Secret] == nil {
			writes[sudo.Secret] = map[string]string{}
		}
		writes[sudo.Secret][sudo.Key] = request.SudoPassword
	}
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
