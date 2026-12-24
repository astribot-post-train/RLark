package utils

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecodeJSONBody(t *testing.T) {
	oversized := func(err error) bool {
		var tooLarge *http.MaxBytesError
		return errors.As(err, &tooLarge)
	}
	for _, test := range []struct {
		name, body string
		want       func(error) bool
	}{
		{"one value", `{"name":"a"}` + "\n", func(err error) bool { return err == nil }},
		{"empty", "", func(err error) bool { return err == io.EOF }},
		{"unknown field", `{"other":"a"}`, func(err error) bool { return err != nil && !oversized(err) }},
		{"second value", `{"name":"a"}{}`, func(err error) bool { return err != nil && !oversized(err) }},
		{"trailing text", `{"name":"a"}x`, func(err error) bool { return err != nil && !oversized(err) }},
		{"over the limit", `{"name":"` + strings.Repeat("a", 64) + `"}`, oversized},
		{"over the limit after the value", `{"name":"a"}` + strings.Repeat(" ", 64), oversized},
	} {
		t.Run(test.name, func(t *testing.T) {
			var dst struct{ Name string }
			request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(test.body))
			if err := DecodeJSONBody(httptest.NewRecorder(), request, &dst, 32); !test.want(err) {
				t.Fatalf("DecodeJSONBody() = %v", err)
			}
		})
	}
}
