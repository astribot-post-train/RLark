package stationidentity

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"time"
)

// stationPeerProbe separates TCP setup from the health request made over the
// connected peer socket. An older peer with no successful HTTP response still
// produces the original TCP observation.
func stationPeerProbe(ctx context.Context, address string) (time.Duration, *time.Duration, error) {
	started := time.Now()
	connection, err := (&net.Dialer{}).DialContext(ctx, "tcp4", address)
	if err != nil {
		return 0, nil, err
	}
	connect := time.Since(started)
	defer func() { _ = connection.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stop()
	if deadline, ok := ctx.Deadline(); ok {
		if err := connection.SetDeadline(deadline); err != nil {
			return connect, nil, nil
		}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+"/healthz", nil)
	if err != nil {
		return connect, nil, nil
	}
	request.Close = true
	started = time.Now()
	if err := request.Write(connection); err != nil {
		return connect, nil, nil
	}
	reader := bufio.NewReader(io.LimitReader(connection, 16<<10))
	if response, err := http.ReadResponse(reader, request); err == nil && response.StatusCode == http.StatusOK {
		elapsed := time.Since(started)
		if elapsed <= stationPeerProbeBudget {
			return connect, &elapsed, nil
		}
	}
	return connect, nil, nil
}
