package controller

import (
	"context"
	"time"

	"k8s.io/apimachinery/pkg/util/wait"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/manager"
)

// Periodically has the leader do what report does now and then every period; name is its logger's, and what says in the
// log what failed.
func Periodically(name, what string, period time.Duration, report func(context.Context) error) manager.Runnable {
	log := ctrl.Log.WithName(name)
	return manager.RunnableFunc(func(ctx context.Context) error {
		wait.NonSlidingUntilWithContext(ctx, func(ctx context.Context) {
			if err := report(ctx); err != nil {
				log.Error(err, what)
			}
		}, period)
		return nil
	})
}
