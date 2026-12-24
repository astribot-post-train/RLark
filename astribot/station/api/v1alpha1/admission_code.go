package v1alpha1

import (
	"time"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/digest"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// OpenFor opens the admission for a new code issuedBy gives out at now; what an earlier code was redeemed with goes.
func (s *NodeAdmissionSpec) OpenFor(code, issuedBy string, now time.Time, ttl time.Duration) {
	issuedAt := metav1.NewTime(now)
	s.CodeHash, s.ExpiresAt = digest.Hex([]byte(code)), metav1.NewTime(now.Add(ttl))
	s.IssuedBy, s.IssuedAt = issuedBy, &issuedAt
	s.PublicKey, s.RedeemedAt = "", nil
}
