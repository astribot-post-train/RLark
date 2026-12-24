package httpdrain

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestServeLetsTheRequestInFlightFinish(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		cancel()
		time.Sleep(200 * time.Millisecond)
		_, _ = io.WriteString(w, "whole")
	})}
	served := make(chan error, 1)
	go func() { served <- Serve(ctx, server, 5*time.Second, func() error { return server.Serve(listener) }) }()
	answered := make(chan string, 1)
	go func() {
		response, err := http.Get("http://" + listener.Addr().String())
		if err != nil {
			answered <- err.Error()
			return
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		answered <- string(body)
	}()
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	if got := <-answered; got != "whole" {
		t.Fatalf("the request in flight got %q", got)
	}
}

func TestServeReportsAnAddressItCannotListenOn(t *testing.T) {
	server := &http.Server{Addr: "127.0.0.1:-1"}
	if err := Serve(t.Context(), server, time.Second, server.ListenAndServe); err == nil {
		t.Fatal("no error")
	}
}
