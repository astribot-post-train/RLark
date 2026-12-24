package stationapi

import (
	"encoding/json"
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
		writeError(w, r, http.StatusUnsupportedMediaType, "application/json required")
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, r, http.StatusBadRequest, "invalid request body")
		return false
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		writeError(w, r, http.StatusBadRequest, "invalid request body")
		return false
	}
	return true
}

// unavailable logs the failure of what and answers with message alone: the caller is not told what is behind it.
func unavailable(w http.ResponseWriter, r *http.Request, what string, err error, message string) {
	log.Printf("%s: %v", what, err)
	writeError(w, r, http.StatusServiceUnavailable, message)
}

var joinCodePath = regexp.MustCompile(`^/b/[^/]+`)

// writeError refuses the request and logs why: the caller may be an agent nobody watches. The path of /b/<code> is
// logged without the code, which may still open a join.
func writeError(w http.ResponseWriter, r *http.Request, status int, message string) {
	path := joinCodePath.ReplaceAllString(r.URL.Path, "/b/***")
	log.Printf("%s %s from %s: %d %s", r.Method, path, r.RemoteAddr, status, message)
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
