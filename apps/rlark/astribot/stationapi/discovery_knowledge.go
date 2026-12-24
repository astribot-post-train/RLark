package stationapi

import (
	"context"
	"slices"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/astribot/stationidentity"
	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
	"github.com/rlinf/rlark/astribot/station/api/v1alpha1"
	"k8s.io/client-go/dynamic"
)

// siteKnowledge is what the hosts of a report are judged by, besides the site's Machines.
type siteKnowledge struct {
	// members is the addresses of the site's enrolled members, classOf the NodeClass of each factory host key.
	members map[string]bool
	classOf map[string]string
	// entryKeyOf is the host key each joined machine's entry device was given, joinedKeys those keys.
	entryKeyOf map[joinedNode]string
	joinedKeys map[string]bool
}

type joinedNode struct{ clusterID, name string }

func readSiteKnowledge(ctx context.Context, client dynamic.Interface, site string) (none siteKnowledge, err error) {
	enrollments, err := typedobject.ListAll[v1alpha1.NetworkEnrollment](
		ctx, client.Resource(stationidentity.NetworkEnrollmentGVR), "enrolled members")
	if err != nil {
		return none, err
	}
	classes, err := typedobject.ListAll[v1alpha1.NodeClass](ctx, client.Resource(stationidentity.NodeClassGVR), "NodeClasses")
	if err != nil {
		return none, err
	}
	admissions, err := typedobject.ListAll[v1alpha1.NodeAdmission](
		ctx, client.Resource(stationidentity.NodeAdmissionGVR), "NodeAdmissions")
	if err != nil {
		return none, err
	}
	knowledge := siteKnowledge{
		members: siteMembers(site, enrollments), classOf: map[string]string{},
		entryKeyOf: map[joinedNode]string{}, joinedKeys: map[string]bool{},
	}
	for _, class := range classes {
		if class.Spec.Discovery == nil {
			continue
		}
		for _, fingerprint := range class.Spec.Discovery.HostKeyFingerprints {
			knowledge.classOf[fingerprint] = class.Name
		}
	}
	for _, admission := range admissions {
		if key := admission.Annotations[v1alpha1.EntryHostKeyAnnotation]; key != "" {
			knowledge.entryKeyOf[joinedNode{admission.Spec.ClusterID, admission.Name}] = key
			knowledge.joinedKeys[key] = true
		}
	}
	return knowledge, nil
}

// siteMembers is the addresses of the site's enrolled members: a report of one does not make it a candidate.
func siteMembers(site string, enrollments []v1alpha1.NetworkEnrollment) map[string]bool {
	members := map[string]bool{}
	for _, enrollment := range enrollments {
		if enrollment.Status.Site != site || enrollment.Status.Phase != v1alpha1.NetworkEnrollmentEnrolled {
			continue
		}
		for _, address := range append(enrollment.Spec.Addresses, enrollment.Status.Address) {
			members[address] = true
		}
	}
	return members
}

// plainHostKeys are the host key algorithms of a plain SSH server.
var plainHostKeys = []string{"ssh-ed25519", "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521", "ssh-rsa"}

// mayBeCandidate says a host no class claims may become a Machine: the hub saw a plain SSH server, and it is on a private
// network and neither a member nor a joined machine.
func (k siteKnowledge) mayBeCandidate(host discoveredHost) bool {
	privateNetwork := host.ip.IsPrivate() || host.ip.IsLinkLocalUnicast()
	known := k.joinedKeys[host.HostKey] || k.members[host.Address]
	plainSSH := slices.Contains(plainHostKeys, host.HostKeyAlgorithm) &&
		strings.HasPrefix(host.Banner, "SSH-") && !strings.ContainsAny(host.Banner, "\r\n")
	return host.Unclassified && privateNetwork && !known && plainSSH
}
