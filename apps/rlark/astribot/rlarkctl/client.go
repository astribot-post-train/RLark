package rlarkctl

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/rlinf/rlark/apps/rlark/astribot/robotbatch"
)

// client calls the console's API with a token.
type client struct {
	base  *url.URL
	token string
	http  *http.Client

	reading sync.Mutex
	read    map[string][]any
}

// rows are a list's, read once by a command that looks several of its targets up in it.
func (c *client) rows(ctx context.Context, path string) ([]any, error) {
	c.reading.Lock()
	defer c.reading.Unlock()
	if rows, ok := c.read[path]; ok {
		return rows, nil
	}
	rows, err := c.list(ctx, path, nil)
	if err != nil {
		return nil, err
	}
	c.read[path] = rows
	return rows, nil
}

func newClient(address, token string) (*client, error) {
	base, err := url.Parse(address)
	if err != nil || base.Host == "" || base.Scheme != "http" && base.Scheme != "https" {
		return nil, fmt.Errorf("%q is not an http or https address", address)
	}
	// A redirect is the console's sign-in page, never an answer.
	return &client{base: base, token: token, read: map[string][]any{},
		http: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// apiError is an answer that refused.
type apiError struct {
	status  int
	message string
}

func (e *apiError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.status, e.message) }

// errMotion: a robot is moved at once only by a person who sees it and has its emergency stop at hand. A command cannot
// show that anyone does, so none here asks for it. robot pose --desired=home is not that: it leaves a desire, which the
// robot's own power service follows once the robot is idle and ready, and its question says so.
var errMotion = errors.New("moving a robot at once is not a command: press the button in the console, next to the robot (robot stop-move stops it)")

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
	if method != http.MethodGet && strings.HasSuffix(path.Clean(target.Path), "/robots/pose") {
		if body, err = poseBody(body); err != nil {
			return nil, err
		}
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

// poseBody lets through only a pose request that reads a roll call or stops (errMotion).
func poseBody(body io.Reader) (io.Reader, error) {
	if body == nil {
		return nil, errMotion
	}
	data, err := io.ReadAll(body)
	if err != nil {
		return nil, err
	}
	var pose struct {
		Action    string           `json:"action"`
		Robots    []robotbatch.Ref `json:"robots"`
		RequestID string           `json:"request_id,omitempty"`
	}
	unmoving := []string{"stop", "roll_call_status", "roll_call_stop"}
	if json.Unmarshal(data, &pose) != nil || !slices.Contains(unmoving, pose.Action) {
		return nil, errMotion
	}
	// Forward only the parsed read or stop, since duplicate fields might otherwise select another action.
	data, _ = json.Marshal(pose)
	return bytes.NewReader(data), nil
}

// call sends body as JSON (nil: none) and decodes the answer: JSON, or its text when it is not.
func (c *client) call(ctx context.Context, method, address string, body any) (any, error) {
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
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, err
	}
	return decode(data), nil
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

// pageTokens are the fields in which a list's answer says that there is more, and the query's parameter that asks for
// it. The answer tells and not the endpoint: the Gateway answers one list from its database or from Kubernetes.
var pageTokens = []struct{ field, parameter string }{
	{"continue", "continue"},
	{"metadata.continue", "continue"},
	{"next", "last"},          // a registry's repositories and tags
	{"next_marker", "marker"}, // a storage's files
	{"nextCursor", "cursor"},  // the measured paths
}

// nextPage is the query's parameter, and its value, that gets the page after the rows read so far; "" when it was the
// last. What the database keeps has no token: its answer counts a total, and the offset is what was read.
func nextPage(answer any, read int) (parameter, value string) {
	if text(answer, "is_truncated") == "false" {
		return "", ""
	}
	for _, page := range pageTokens {
		if token := text(answer, page.field); token != "" {
			return page.parameter, token
		}
	}
	if lookup(answer, "kind") == nil && len(items(answer)) > 0 && number(answer, "total") > read {
		return "offset", strconv.Itoa(read)
	}
	return "", ""
}

// list reads the rows of every page of a list. A caller who asks for a page gets that page.
func (c *client) list(ctx context.Context, address string, query url.Values) ([]any, error) {
	asked := url.Values{}
	maps.Copy(asked, query)
	onePage := slices.ContainsFunc([]string{"limit", "offset", "cursor", "maxKeys"}, asked.Has)
	var rows []any
	for {
		answer, err := c.call(ctx, http.MethodGet, withQuery(address, asked), nil)
		if err != nil {
			return nil, err
		}
		rows = append(rows, items(answer)...)
		parameter, value := nextPage(answer, len(rows))
		if onePage || parameter == "" {
			return rows, nil
		}
		asked.Set(parameter, value)
	}
}
