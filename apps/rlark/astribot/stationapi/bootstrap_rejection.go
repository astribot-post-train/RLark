package stationapi

import "net/http"

// codeRejection is why a code opens nothing for the machine that shows it, and the HTTP status that says so.
type codeRejection struct {
	Status int
	Reason string
}

func (r *codeRejection) Error() string { return r.Reason }

var (
	errUnknownCode        = &codeRejection{http.StatusNotFound, "unknown code"}
	errCodeRetired        = &codeRejection{http.StatusGone, "the code is being retired"}
	errCodeExpired        = &codeRejection{http.StatusGone, "the code has expired"}
	errCodeOfAnother      = &codeRejection{http.StatusConflict, "the code was redeemed by another machine"}
	errCodeJoined         = &codeRejection{http.StatusGone, "the node has already joined"}
	errNotForControlPlane = &codeRejection{http.StatusConflict, "the code is not this machine's for a control plane"}
)
