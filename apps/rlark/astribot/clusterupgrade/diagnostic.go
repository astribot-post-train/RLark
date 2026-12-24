package clusterupgrade

import (
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"slices"

	"github.com/rlinf/rlark/apps/rlark/astribot/clusterupgrade/memberlease"
)

// Diagnostic is the subset of an executor failure that is safe to show in the
// management API. Executors log detailed errors locally and only publish this
// structured message. An arbitrary container termination message is not public.
type Diagnostic struct {
	Kind   string `json:"kind"`
	Field  string `json:"field,omitempty"`
	Holder string `json:"holder,omitempty"`
}

// What a final result can say besides a LeaseConflict and a FieldError. A member's broker refuses an attempt with
// ErrBatchAuthority, ErrManagedBaseline and ErrTargetChanged.
var (
	ErrRolledBack     = errors.New("upgrade failed and the previous images were restored")
	ErrRollbackFailed = errors.New("upgrade failed and rollback did not complete")
	ErrTargetChanged  = errors.New("cluster Agent target changed during the upgrade")

	ErrStockRecoveryUnverified = errors.New(
		"stock upgrade recovery cannot verify the original attempt or rollback baseline")

	ErrBatchAuthority  = errors.New("member can write upgrade approval resources or its permissions could not be verified")
	ErrManagedBaseline = errors.New("node Agent baseline has not converged")
)

var fieldName = regexp.MustCompile(`^[a-z][a-z0-9.-]{0,79}$`)
var holderName = regexp.MustCompile(`^(` + memberlease.UpgradeJobHolder + `|` + memberlease.ReleaseHolder + `)[a-f0-9-]{36}$`)

const (
	kindUnsupportedField = "unsupported-field"
	kindLeaseConflict    = "lock-conflict"
)

// finalResults are the kinds without a parameter. An error is of the first kind whose causes it all has.
var finalResults = []struct {
	kind, message string
	causes        []error
}{
	{"rollback-conflict", "rollback stopped because the target changed during the upgrade",
		[]error{ErrRollbackFailed, ErrTargetChanged}},
	{"rollout-failed", "the updated Agent failed to become ready", []error{ErrRolledBack}},
	{"managed-authority", "member upgrade permissions must be verified before approving the managed job",
		[]error{ErrBatchAuthority}},
	{"managed-baseline", "wait for the current node Agent rollout to converge", []error{ErrManagedBaseline}},
	{"stock-recovery-unverified", "the original stock upgrade or rollback baseline could not be verified",
		[]error{ErrStockRecoveryUnverified}},
}

func PublicMessage(raw string) string {
	var diagnostic Diagnostic
	if err := json.Unmarshal([]byte(raw), &diagnostic); err != nil {
		return ""
	}
	switch {
	case diagnostic.Kind == kindUnsupportedField && fieldName.MatchString(diagnostic.Field):
		return (&FieldError{Field: diagnostic.Field}).Error()
	case diagnostic.Kind == kindLeaseConflict && holderName.MatchString(diagnostic.Holder):
		return "the target cluster is held by " + diagnostic.Holder
	case diagnostic.Kind == kindLeaseConflict:
		return "the target cluster is held by another upgrade or release"
	}
	for _, result := range finalResults {
		if result.kind == diagnostic.Kind {
			return result.message
		}
	}
	return ""
}

func WriteJobDiagnostic(err error) {
	data, _ := json.Marshal(diagnose(err))
	_ = os.WriteFile("/dev/termination-log", data, 0o600)
}

func diagnose(err error) Diagnostic {
	var conflict *memberlease.LeaseConflict
	if errors.As(err, &conflict) {
		return Diagnostic{Kind: kindLeaseConflict, Holder: conflict.Holder}
	}
	var field *FieldError
	if errors.As(err, &field) {
		return Diagnostic{Kind: kindUnsupportedField, Field: field.Field}
	}
	for _, result := range finalResults {
		absent := func(cause error) bool { return !errors.Is(err, cause) }
		if !slices.ContainsFunc(result.causes, absent) {
			return Diagnostic{Kind: result.kind}
		}
	}
	return Diagnostic{Kind: "execution-failed"}
}
