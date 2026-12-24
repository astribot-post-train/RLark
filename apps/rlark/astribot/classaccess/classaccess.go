// Package classaccess keeps the passwords every machine of a NodeClass has. They are values of job secrets: the class
// names each by secret and key (access.entry.password, access.node.password, access.node.sudoPassword) and
// station-controller reads them where it logs in. The node's are entered here, once for the class. What is entered is
// never answered: a read says whether a value is there, and who entered it when.
package classaccess

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/utils/ptr"

	"github.com/rlinf/rlark/apps/rlark/astribot/jobsecret"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

// PasswordsSetAnnotation says, on the NodeClass, who entered the node's passwords and when. Writing it is also what has
// station-controller look at the class's machines anew.
const PasswordsSetAnnotation = "station.rlark.io/node-passwords-set"

// passwordEntry is what PasswordsSetAnnotation holds.
type passwordEntry struct {
	By string `json:"by"`
	At string `json:"at"`
}

// Service has the NodeClasses and the job secrets they name.
type Service struct {
	NodeClasses dynamic.ResourceInterface
	Secrets     jobsecret.Store
}

// Request enters the password of the class's computers.
type Request struct {
	NodePassword string `json:"node_password"`
	// SudoPassword is given where the node's sudo asks for another password.
	SudoPassword string `json:"sudo_password,omitempty"`
}

func (r Request) validate() *refuse.Refusal {
	for _, value := range []string{r.NodePassword, r.SudoPassword} {
		if len(value) > 256 || strings.ContainsAny(value, "\r\n\x00") {
			return refuse.Invalid("a password is one line of at most 256 characters")
		}
	}
	if r.NodePassword == "" {
		return refuse.Invalid("node_password is required")
	}
	return nil
}

// Of says which passwords of a class are there, nil for a class that declares no access.
func (s Service) Of(ctx context.Context, class *stationv1alpha1.NodeClass) (*stations.MachineClassAccess, error) {
	if class.Spec.Access == nil {
		return nil, nil
	}
	entry, node := class.Spec.Access.Entry.Password, class.Spec.Access.Node.Password
	sudo := ptr.Deref(class.Spec.Access.Node.SudoPassword, stationv1alpha1.SecretValue{})
	stored, err := s.valuesOf(ctx, entry.Secret, node.Secret, sudo.Secret)
	if err != nil {
		return nil, err
	}
	var enteredHere passwordEntry
	_ = json.Unmarshal([]byte(class.Annotations[PasswordsSetAnnotation]), &enteredHere)
	password := func(ref stationv1alpha1.SecretValue, entered passwordEntry) stations.MachineClassPassword {
		if stored[ref.Secret][ref.Key] == "" {
			return stations.MachineClassPassword{Secret: ref.Secret, Key: ref.Key}
		}
		return stations.MachineClassPassword{Secret: ref.Secret, Key: ref.Key, Configured: true, SetBy: entered.By, SetAt: entered.At}
	}
	access := &stations.MachineClassAccess{Entry: password(entry, passwordEntry{}), Node: password(node, enteredHere)}
	if sudo.Secret != "" {
		access.Sudo = ptr.To(password(sudo, enteredHere))
	}
	return access, nil
}

// valuesOf reads each job secret named once; one that does not exist has no values.
func (s Service) valuesOf(ctx context.Context, secrets ...string) (map[string]map[string]string, error) {
	values := map[string]map[string]string{}
	for _, secret := range secrets {
		if _, read := values[secret]; read || secret == "" {
			continue
		}
		_, stored, err := s.Secrets.Get(ctx, secret)
		if err != nil && !apierrors.IsNotFound(err) {
			return nil, err
		}
		values[secret] = stored.Data
	}
	return values, nil
}

// classWithAccess is the NodeClass of the name, which has to declare access.
func (s Service) classWithAccess(ctx context.Context, name string) (*stationv1alpha1.NodeClass, *refuse.Refusal) {
	class, err := typedobject.Get[stationv1alpha1.NodeClass](ctx, s.NodeClasses, name)
	if refused := refuse.Lookup(err, "no such NodeClass", refuse.NodeClassRequestFailed); refused != nil {
		return nil, refused
	}
	if class.Spec.Access == nil {
		return nil, refuse.Conflict("the NodeClass declares no access")
	}
	return &class, nil
}

// Read says which passwords of the NodeClass are there.
func (s Service) Read(ctx context.Context, name string) (*stations.MachineClassAccess, *refuse.Refusal) {
	class, refused := s.classWithAccess(ctx, name)
	if refused != nil {
		return nil, refused
	}
	access, err := s.Of(ctx, class)
	if err != nil {
		log.FromContext(ctx).Error(err, "read the passwords of a NodeClass", "class", name)
		return nil, refuse.Unavailable("secret request failed")
	}
	return access, nil
}

// Enter makes each password the value the class names, and answers which are there then. The sudo password of a class
// that names none is kept beside the node's password, and the class then names it.
func (s Service) Enter(ctx context.Context, name string, request Request, actor string) (*stations.MachineClassAccess, *refuse.Refusal) {
	if refused := request.validate(); refused != nil {
		return nil, refused
	}
	class, refused := s.classWithAccess(ctx, name)
	if refused != nil {
		return nil, refused
	}
	writes, patch := passwordWrites(class.Spec.Access.Node, request)
	if refused := s.store(ctx, name, actor, writes); refused != nil {
		return nil, refused
	}
	entered, _ := json.Marshal(passwordEntry{By: actor, At: time.Now().UTC().Format(time.RFC3339)})
	patch["metadata"] = map[string]any{"annotations": map[string]any{PasswordsSetAnnotation: string(entered)}}
	body, _ := json.Marshal(patch)
	if _, err := s.NodeClasses.Patch(ctx, name, types.MergePatchType, body, metav1.PatchOptions{}); err != nil {
		log.FromContext(ctx).Error(err, "record who entered the passwords of a NodeClass", "class", name)
		return nil, refuse.Unavailable(refuse.NodeClassRequestFailed)
	}
	return s.Read(ctx, name)
}

// passwordWrites are the values to store, by secret and key, and the patch that has the class name its sudo password
// where it named none.
func passwordWrites(host stationv1alpha1.NodeClassHost, request Request) (writes map[string]map[string]string, patch map[string]any) {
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

// store writes the values into the job secrets that exist, by secret and key, leaving their other values as they are.
func (s Service) store(ctx context.Context, class, actor string, writes map[string]map[string]string) *refuse.Refusal {
	for secret, values := range writes {
		err := s.Secrets.Change(ctx, secret, func(stored *jobsecret.Secret) bool {
			maps.Copy(stored.Data, values)
			return true
		})
		if apierrors.IsNotFound(err) {
			return refuse.Conflict("secret " + secret + ", which the NodeClass names, does not exist; " +
				"create it with the entry device's password first")
		}
		if err != nil {
			log.FromContext(ctx).Error(err, "write the passwords of a NodeClass", "class", class, "secret", secret)
			return refuse.Unavailable("secret request failed")
		}
		log.FromContext(ctx).WithName("audit").Info("node class access", "action", "set", "actor", actor, "class", class, "secret", secret,
			"keys", strings.Join(slices.Collect(maps.Keys(values)), ","))
	}
	return nil
}
