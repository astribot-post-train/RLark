package stationidentity

import "net/http"

// codeRejection is why a code opens nothing for the machine that shows it.
type codeRejection struct{ Reason string }

func (r *codeRejection) Error() string { return r.Reason }

var (
	errUnknownCode        = &codeRejection{"unknown code"}
	errCodeRetired        = &codeRejection{"the code is being retired"}
	errCodeExpired        = &codeRejection{"the code has expired"}
	errCodeOfAnother      = &codeRejection{"the code was redeemed by another machine"}
	errCodeJoined         = &codeRejection{"the node has already joined"}
	errNotForControlPlane = &codeRejection{"the code is not this machine's for a control plane"}
)

func rejectionStatus(rejection *codeRejection) int {
	switch rejection {
	case errUnknownCode:
		return http.StatusNotFound
	case errCodeOfAnother, errNotForControlPlane:
		return http.StatusConflict
	default:
		return http.StatusGone
	}
}
