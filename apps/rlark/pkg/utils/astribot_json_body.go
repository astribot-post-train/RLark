package utils

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// DecodeJSONBody reads a request's body into dst: one JSON value of at most limit bytes, with no field dst lacks.
// An empty body is io.EOF, one over the limit an *http.MaxBytesError.
func DecodeJSONBody(w http.ResponseWriter, r *http.Request, dst any, limit int64) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	switch err := decoder.Decode(new(any)); err {
	case io.EOF:
		return nil
	case nil:
		return errors.New("the body holds more than one JSON value")
	default:
		return err
	}
}
