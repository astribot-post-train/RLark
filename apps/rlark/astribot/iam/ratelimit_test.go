package iam

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestFullFailureTableEmptiesOnceEntriesExpire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := NewServer(newMemoryStore(), time.Hour, false, nil, nil)
		for i := range maxFailureKeys {
			server.failed(fmt.Sprintf("name-%d", i), "10.0.0.1")
		}
		if !server.limited("admin", "10.0.0.2") {
			t.Fatal("a full table let an unknown key in")
		}
		time.Sleep(lockDuration)
		if server.limited("admin", "10.0.0.2") || len(server.failures) != 0 {
			t.Fatalf("still refused with %d expired entries", len(server.failures))
		}
	})
}

func TestFiveFailuresLockOneKeyForThirtySeconds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := NewServer(newMemoryStore(), time.Hour, false, nil, nil)
		for range failuresPerLock {
			if server.limited("admin", "10.0.0.1") {
				t.Fatal("locked before the fifth failure")
			}
			server.failed("admin", "10.0.0.1")
		}
		if !server.limited("admin", "10.0.0.1") || server.limited("admin", "10.0.0.2") {
			t.Fatal("the lock is not of this username and address alone")
		}
		time.Sleep(lockDuration)
		if server.limited("admin", "10.0.0.1") {
			t.Fatal("the lock did not end")
		}
	})
}

func TestImpossibleUsernameIsNeitherCountedNorRecorded(t *testing.T) {
	store := newMemoryStore()
	server := NewServer(store, time.Hour, false, nil, nil)
	name := strings.Repeat("a", 1<<19)
	request := httptest.NewRequest(http.MethodPost, "/api/iam/login", strings.NewReader(`{"username":"`+name+`","password":"x"}`))
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized || len(server.failures) != 0 {
		t.Fatalf("status %d, %d failures kept", response.Code, len(server.failures))
	}
	if len(store.events) != 1 || store.events[0].Actor != "anonymous" || store.events[0].Target != "" {
		t.Fatal("the attempt was not audited without its name")
	}
}
