package stationidentity

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStationPeerProbeMeasuresHTTPResponseAfterTCPConnect(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusServiceUnavailable} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/healthz" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(status)
		}))
		addr := strings.TrimPrefix(server.URL, "http://")
		setup, response, err := stationPeerProbe(t.Context(), addr)
		server.Close()
		if err != nil || setup <= 0 || (status == http.StatusOK) != (response != nil) {
			t.Fatalf("status %d: setup=%v response=%v err=%v", status, setup, response, err)
		}
		if response != nil && (*response <= 0 || *response > 3*time.Second) {
			t.Fatalf("unexpected response duration %v", *response)
		}
	}
}
