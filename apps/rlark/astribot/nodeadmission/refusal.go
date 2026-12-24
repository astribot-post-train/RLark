package nodeadmission

import (
	"context"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/pkg/log"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

var errRetired = refuse.Conflict("the admission is being retired")

func writeError(ctx context.Context, err error) *refuse.Refusal {
	switch {
	case err == nil:
		return nil
	case apierrors.IsConflict(err) || apierrors.IsAlreadyExists(err):
		return refuse.Conflict("the admission changed meanwhile; try again")
	case apierrors.IsInvalid(err):
		return refuse.Invalid("the management plane rejected the admission")
	default:
		log.FromContext(ctx).Error(err, "write NodeAdmission")
		return refuse.Unavailable("NodeAdmission request failed")
	}
}
