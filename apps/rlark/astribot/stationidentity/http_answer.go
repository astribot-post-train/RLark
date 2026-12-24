package stationidentity

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"regexp"
)

// decodeBody reads the one JSON object of a request into dst; if it cannot, it has answered the request.
func decodeBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	mediaType, _, mediaErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaErr != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "application/json required")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}

func writeAuthError(w http.ResponseWriter, clusterID string, err error) {
	log.Printf("identity for cluster %q: %v", clusterID, err)
	if errors.Is(err, ErrIdentityUnavailable) {
		writeError(w, http.StatusServiceUnavailable, "identity verification unavailable")
		return
	}
	writeError(w, http.StatusUnauthorized, "identity rejected")
}

// refusal carries the request to writeError, which logs why it was refused:
// the caller sees only the status and its error body, and it may be an agent
// nobody watches. The proof challenge, a 401 of every handshake, is not logged.
// The path of /b/<code> is logged without the code, which may still open a join.
type refusal struct {
	http.ResponseWriter
	request *http.Request
}

// Unwrap lets http.ResponseController reach the server's writer (the
// installer bundle's long write deadline).
func (w refusal) Unwrap() http.ResponseWriter { return w.ResponseWriter }

var joinCodePath = regexp.MustCompile(`^/b/[^/]+`)

// unavailable logs the failure of what and answers with message alone: the caller is not told what is behind it.
func unavailable(w http.ResponseWriter, what string, err error, message string) {
	log.Printf("%s: %v", what, err)
	writeError(w, http.StatusServiceUnavailable, message)
}

func writeError(w http.ResponseWriter, status int, message string) {
	if refused, ok := w.(refusal); ok {
		log.Printf("%s %s from %s: %d %s", refused.request.Method, joinCodePath.ReplaceAllString(refused.request.URL.Path, "/b/***"), refused.request.RemoteAddr, status, message)
	}
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
