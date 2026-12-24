package rlarkctl

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	rlark "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
)

// client calls the console's API with a token.
type client struct {
	base  *url.URL
	token string
	http  *http.Client

	nodes    readOnce[rlark.Node]
	clusters readOnce[cluster]
}

func newClient(address, token string) (*client, error) {
	base, err := url.Parse(address)
	if err != nil || base.Host == "" || base.Scheme != "http" && base.Scheme != "https" {
		return nil, fmt.Errorf("%q is not an http or https address", address)
	}
	// A redirect is the console's sign-in page, never an answer.
	return &client{base: base, token: token,
		http: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// apiError is an answer that refused.
type apiError struct {
	status  int
	message string
}

func (e *apiError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.status, e.message) }

// send makes the request and returns an answer of status 2xx, whose body the caller closes.
func (c *client) send(ctx context.Context, method, address string, contentType string, body io.Reader) (*http.Response, error) {
	reference, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(reference.Path, "/") || reference.Host != "" {
		return nil, fmt.Errorf("%q is not a path of the API", address)
	}
	// The whole address is judged, not only its path under the base: a base that ends in a query would hide it.
	target, err := url.Parse(strings.TrimRight(c.base.String(), "/") + address)
	if err != nil {
		return nil, err
	}
	if body, err = withoutMotion(method, target, body); err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return nil, err
	}
	if c.token != "" {
		request.Header.Set("Authorization", "Bearer "+c.token)
	}
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	response, err := c.http.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode/100 == 2 {
		return response, nil
	}
	return nil, answerError(response)
}

// answerError is a failed answer's error: the error or message its JSON body names, else the body's text.
func answerError(response *http.Response) error {
	defer response.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	message := strings.TrimSpace(string(data))
	var said map[string]any
	if json.Unmarshal(data, &said) == nil {
		for _, field := range []string{"error", "message"} {
			if text, ok := said[field].(string); ok && text != "" {
				message = text
			}
		}
	}
	if response.StatusCode == http.StatusUnauthorized {
		message = cmp.Or(message, "not signed in") + " (rlarkctl login)"
	}
	return &apiError{response.StatusCode, cmp.Or(message, response.Status)}
}

// fetch sends body as JSON (nil: none) and returns the answer.
func (c *client) fetch(ctx context.Context, method, address string, body any) ([]byte, error) {
	var reader io.Reader
	contentType := ""
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader, contentType = bytes.NewReader(data), "application/json"
	}
	response, err := c.send(ctx, method, address, contentType, reader)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	return io.ReadAll(response.Body)
}

// call is fetch with the answer decoded: JSON, or its text when it is not.
func (c *client) call(ctx context.Context, method, address string, body any) (any, error) {
	data, err := c.fetch(ctx, method, address, body)
	if err != nil {
		return nil, err
	}
	return decode(data), nil
}

// read gets an object of the API.
func read[T any](ctx context.Context, c *client, address string) (T, error) {
	var object T
	data, err := c.fetch(ctx, http.MethodGet, address, nil)
	if err != nil {
		return object, err
	}
	return object, json.Unmarshal(data, &object)
}

// typed reads a decoded answer, or rows of one, as T.
func typed[T any](value any) (T, error) {
	var object T
	data, err := json.Marshal(value)
	if err != nil {
		return object, err
	}
	return object, json.Unmarshal(data, &object)
}

// decode keeps numbers as they are written; what is not JSON stays text, and nothing is nil.
func decode(data []byte) any {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil || decoder.More() {
		return string(data)
	}
	return value
}

// withQuery keeps the slashes of the values: the console's sign-in service refuses an address with %2F anywhere in it,
// and one that ends with a slash.
func withQuery(address string, values url.Values) string {
	encoded := strings.ReplaceAll(values.Encode(), "%2F", "/")
	if encoded == "" {
		return address
	}
	if strings.HasSuffix(encoded, "/") {
		encoded += "&"
	}
	return address + "?" + encoded
}
