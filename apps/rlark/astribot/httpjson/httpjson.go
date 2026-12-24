// Package httpjson reads and writes the JSON bodies of our own HTTP services.
package httpjson

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// Decode reads a body of at most limit bytes into value: exactly one JSON value, without fields value does not have.
// An empty body is io.EOF, one over the limit an *http.MaxBytesError.
func Decode(w http.ResponseWriter, r *http.Request, limit int64, value any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	switch err := decoder.Decode(new(json.RawMessage)); err {
	case io.EOF:
		return nil
	case nil:
		return errors.New("multiple JSON values")
	default:
		return err
	}
}

// Write answers with the status and value as the JSON body.
func Write(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
