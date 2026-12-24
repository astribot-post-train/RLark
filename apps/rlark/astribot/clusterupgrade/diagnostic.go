package clusterupgrade

import (
	"encoding/json"
	"errors"
	"os"
	"regexp"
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
var holderName = regexp.MustCompile(`^(` + upgradeJobHolder + `|` + ReleaseHolder + `)[a-f0-9-]{36}$`)

func PublicMessage(raw string) string {
	if len(raw) > 512 {
		return ""
	}
	var diagnostic Diagnostic
	if err := json.Unmarshal([]byte(raw), &diagnostic); err != nil {
		return ""
	}
	switch diagnostic.Kind {
	case "unsupported-field":
		if fieldName.MatchString(diagnostic.Field) {
			return "unsupported DeployConfig field " + diagnostic.Field
		}
	case "lock-conflict":
		if holderName.MatchString(diagnostic.Holder) {
			return "the target cluster is held by " + diagnostic.Holder
		}
		return "the target cluster is held by another upgrade or release"
	case "rollout-failed":
		return "the updated Agent failed to become ready"
	case "managed-authority":
		return "member upgrade permissions must be verified before approving the managed job"
	case "managed-baseline":
		return "wait for the current node Agent rollout to converge"
	case "stock-recovery-unverified":
		return "the original stock upgrade or rollback baseline could not be verified"
	case "rollback-conflict":
		return "rollback stopped because the target changed during the upgrade"
	}
	return ""
}

func WriteJobDiagnostic(err error) {
	diagnostic := Diagnostic{Kind: "execution-failed"}
	var conflict *LeaseConflict
	var field *FieldError
	switch {
	case errors.As(err, &conflict):
		diagnostic = Diagnostic{Kind: "lock-conflict", Holder: conflict.Holder}
	case errors.As(err, &field):
		diagnostic = Diagnostic{Kind: "unsupported-field", Field: field.Field}
	case errors.Is(err, ErrRollbackFailed) && errors.Is(err, ErrTargetChanged):
		diagnostic.Kind = "rollback-conflict"
	case errors.Is(err, ErrRolledBack):
		diagnostic.Kind = "rollout-failed"
	case errors.Is(err, ErrBatchAuthority):
		diagnostic.Kind = "managed-authority"
	case errors.Is(err, ErrManagedBaseline):
		diagnostic.Kind = "managed-baseline"
	case errors.Is(err, ErrStockRecoveryUnverified):
		diagnostic.Kind = "stock-recovery-unverified"
	}
	data, _ := json.Marshal(diagnostic)
	_ = os.WriteFile("/dev/termination-log", data, 0o600)
}
