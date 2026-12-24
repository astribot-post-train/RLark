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
	"slices"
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
	if err != nil || base.Host == "" || !slices.Contains([]string{"http", "https"}, base.Scheme) {
		return nil, fmt.Errorf("%q is not an http or https address", address)
	}
	// A path put behind a query would be part of it, and the server would see the base's.
	if strings.ContainsAny(address, "?#") {
		return nil, fmt.Errorf("%q has a query or a fragment: give the address without it", address)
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

// at is a path of the API, with its query, under the base.
func (c *client) at(path string) (*url.URL, error) {
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return nil, fmt.Errorf("%q is not a path of the API", path)
	}
	return url.Parse(c.base.String() + path)
}

// send makes the request and returns an answer of status 2xx, whose body the caller closes.
func (c *client) send(ctx context.Context, method, address, contentType string, body io.Reader) (*http.Response, error) {
	target, err := c.at(address)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return nil, err
	}
	if c.token != "" {
		request.Header.Set("Authorization", "Bearer "+c.token)
	}
	if contentType != "" && request.Body != http.NoBody {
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

// answerError is a failed answer's error: the message or error its JSON body names, else the body's text.
func answerError(response *http.Response) error {
	defer response.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	var said struct{ Error, Message string }
	_ = json.Unmarshal(data, &said)
	message := cmp.Or(said.Message, said.Error, strings.TrimSpace(string(data)))
	if response.StatusCode == http.StatusUnauthorized {
		message = cmp.Or(message, "not signed in") + " (rlarkctl login)"
	}
	return &apiError{response.StatusCode, cmp.Or(message, response.Status)}
}

// fetch sends body as JSON (nil: none) and returns the answer.
func (c *client) fetch(ctx context.Context, method, address string, body object) ([]byte, error) {
	var data []byte
	if body != nil {
		var err error
		if data, err = json.Marshal(body); err != nil {
			return nil, err
		}
	}
	response, err := c.send(ctx, method, address, "application/json", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	return io.ReadAll(response.Body)
}

// call is fetch with the answer decoded: JSON, or its text when it is not.
func (c *client) call(ctx context.Context, method, address string, body object) (any, error) {
	data, err := c.fetch(ctx, method, address, body)
	if err != nil {
		return nil, err
	}
	return decode(data), nil
}

// read gets an object of the API.
func read[T any](ctx context.Context, c *client, address string) (T, error) {
	return ask[T](ctx, c, http.MethodGet, address, nil)
}

// ask is fetch with the answer read as T.
func ask[T any](ctx context.Context, c *client, method, address string, body object) (T, error) {
	var object T
	data, err := c.fetch(ctx, method, address, body)
	if err != nil {
		return object, err
	}
	return object, json.Unmarshal(data, &object)
}

// typed reads a decoded answer, or rows of one, as T.
func typed[T any](value any) (T, error) {
	var object T
	data, _ := json.Marshal(value) // it was JSON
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
