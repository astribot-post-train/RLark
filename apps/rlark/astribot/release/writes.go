package release

import (
	"context"
	"errors"

	"github.com/rlinf/rlark/apps/rlark/astribot/nodeagent"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// ErrRefused is a write the management plane must not take as it is (a required value missing, a version
// the catalog does not have): asking again does not help.
var ErrRefused = errors.New("refused")

// retryWrite writes until the management plane takes it: a write that conflicts with another (the object
// changed meanwhile) or meets the plane busy or unreachable is asked again until the stage's time is up; one it
// refuses (ErrRefused, forbidden, invalid, absent) is not.
func (r *Run) retryWrite(ctx context.Context, write func() error) error {
	return r.wait(ctx, "a write", r.Timeout, func() (string, error) {
		err := write()
		switch {
		case err == nil:
			return "", nil
		case errors.Is(err, ErrRefused), errors.Is(err, nodeagent.ErrImageDeclarationChanged),
			apierrors.IsForbidden(err), apierrors.IsInvalid(err), apierrors.IsNotFound(err),
			apierrors.IsBadRequest(err), apierrors.IsUnauthorized(err), apierrors.IsAlreadyExists(err):
			return "", err
		}
		return err.Error(), nil
	})
}
