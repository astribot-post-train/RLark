// Package httpdrain ends an HTTP server without cutting off the requests in flight.
package httpdrain

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// Serve runs listen, server's ListenAndServe or ListenAndServeTLS, until ctx
// ends, and then gives the requests in flight up to grace to finish.
func Serve(ctx context.Context, server *http.Server, grace time.Duration, listen func() error) error {
	drained := make(chan struct{})
	go func() {
		defer close(drained)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), grace)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	if err := listen(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	// listen returns as soon as Shutdown starts; requests in flight have until it ends.
	<-drained
	return nil
}
