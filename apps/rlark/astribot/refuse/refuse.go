// Package refuse says why a request is not carried out. The rules return it, so they are read without the HTTP around
// them, and the handlers answer it in their own envelope.
package refuse

import (
	"net/http"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// Codes of the Gateway's contract that say more than the status of the refusals they are given with.
const (
	InvalidQuery   = "INVALID_QUERY_PARAMETER"
	InvalidBody    = "INVALID_REQUEST_BODY"
	InvalidRequest = "INVALID_REQUEST"
	AlreadyExists  = "RESOURCE_ALREADY_EXISTS"
	NotConfigured  = "NOT_CONFIGURED"
	RobotClaimBusy = "ROBOT_CLAIM_BUSY"
)

// Messages more than one rule or handler answers with when a request to the management API failed.
const (
	StationRequestFailed   = "Station API request failed"
	NodeClassRequestFailed = "NodeClass request failed"
	ClusterRequestFailed   = "Cluster API request failed"
	MachineRequestFailed   = "Machine request failed"
	AdmissionRequestFailed = "NodeAdmission request failed"
	OperationRequestFailed = "NodeOperation request failed"
)

// Refusal has a code only where it says more than the status, and an AnswerReason only where a program tells it from others
// of its code: the Kubernetes API's own, or one of ours. Details are for a program to read.
type Refusal struct {
	Status                      int
	Code, Message, AnswerReason string
	Details                     map[string]any
}

func (r *Refusal) Error() string { return r.Message }

func New(status int, code, message string) *Refusal {
	return &Refusal{Status: status, Code: code, Message: message}
}

// Invalid is a request nothing can be done with as it is written.
func Invalid(message string) *Refusal { return New(http.StatusBadRequest, "", message) }

// Malformed is a request whose body is not what the route takes.
func Malformed(message string) *Refusal { return New(http.StatusBadRequest, InvalidBody, message) }

// Conflict is a request the objects as they are now do not allow.
func Conflict(message string) *Refusal { return New(http.StatusConflict, "", message) }

// ConflictFor is a conflict whose reason the console tells apart from others.
func ConflictFor(reason, message string) *Refusal {
	return &Refusal{Status: http.StatusConflict, Message: message, AnswerReason: reason}
}

// Unavailable is a failure of what the request needs asked.
func Unavailable(message string) *Refusal { return New(http.StatusBadGateway, "", message) }

// Lookup is why an object that was asked for by name is not there: 404 when there is none, 502 when it could not be
// read, nil without an error.
func Lookup(err error, missing, failed string) *Refusal {
	switch {
	case err == nil:
		return nil
	case apierrors.IsNotFound(err):
		return New(http.StatusNotFound, "", missing)
	}
	return Unavailable(failed)
}

// Write is why the API did not take an object as it was written: 409 with changed when the object is no longer the one
// that was read, 400 with the API's message when the schema refuses it, nil for any other error.
func Write(err error, changed string) *Refusal {
	switch {
	case apierrors.IsConflict(err):
		return Conflict(changed)
	case apierrors.IsInvalid(err), apierrors.IsBadRequest(err):
		return Invalid(err.Error())
	}
	return nil
}

// Delete is why an object was not deleted; nil when it was, or was gone already.
func Delete(err error, code, message string) *Refusal {
	if err == nil || apierrors.IsNotFound(err) {
		return nil
	}
	return New(http.StatusBadGateway, code, message)
}
