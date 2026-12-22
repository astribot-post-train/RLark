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
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/spf13/pflag"
)

// config is what rlarkctl login stores: where the console or the Gateway is and the token it takes there. The file is
// its owner's only.
type config struct {
	URL       string `json:"url"`
	Token     string `json:"token,omitempty"`
	User      string `json:"user,omitempty"`
	Role      string `json:"role,omitempty"`
	ExpiresAt string `json:"expiresAt,omitempty"`
}

func configPath() (string, error) {
	if file := os.Getenv("RLARKCTL_CONFIG"); file != "" {
		return file, nil
	}
	dir, err := os.UserConfigDir()
	return filepath.Join(dir, "rlarkctl", "config.json"), err
}

func loadConfig() (config, error) {
	var stored config
	file, err := configPath()
	if err != nil {
		return stored, err
	}
	info, err := os.Stat(file)
	if errors.Is(err, os.ErrNotExist) {
		return stored, nil
	}
	if err != nil {
		return stored, err
	}
	if info.Mode().Perm()&0o077 != 0 {
		return stored, fmt.Errorf("%s holds a token and others may read it: chmod 600 it", file)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return stored, err
	}
	return stored, json.Unmarshal(data, &stored)
}

func (c config) save() error {
	file, err := configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	// CreateTemp makes the file 0600, whatever the umask.
	temporary, err := os.CreateTemp(filepath.Dir(file), ".config-*")
	if err != nil {
		return err
	}
	_, err = temporary.Write(data)
	if err = errors.Join(err, temporary.Close()); err != nil {
		return errors.Join(err, os.Remove(temporary.Name()))
	}
	return os.Rename(temporary.Name(), file)
}

// target is where the commands go, by --url and --token-file, then RLARKCTL_URL and RLARKCTL_TOKEN, then the config.
type target struct{ url, tokenFile string }

func (t *target) flags(fs *pflag.FlagSet) {
	fs.StringVar(&t.url, "url", "", "The console's or the Gateway's address (or RLARKCTL_URL; default the one logged in to)")
	fs.StringVar(&t.tokenFile, "token-file", "", "A file with the token, e.g. a service account's (or RLARKCTL_TOKEN; default the login's)")
}

func (t *target) client() (*client, error) {
	stored, err := loadConfig()
	if err != nil {
		return nil, err
	}
	address := strings.TrimRight(cmp.Or(t.url, os.Getenv("RLARKCTL_URL"), stored.URL), "/")
	if address == "" {
		return nil, errors.New("no address: rlarkctl login --url http://<console>, or --url")
	}
	var token string
	if t.tokenFile != "" {
		data, err := os.ReadFile(t.tokenFile)
		if err != nil {
			return nil, err
		}
		token = strings.TrimSpace(string(data))
	} else if token = os.Getenv("RLARKCTL_TOKEN"); token == "" && address == strings.TrimRight(stored.URL, "/") {
		// The login's token is for the address logged in to only.
		token = stored.Token
	}
	return newClient(address, token)
}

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
	answer, err := c.list(ctx, path, nil)
	if err != nil {
		return nil, err
	}
	rows, _ := items(answer)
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
		Action string `json:"action"`
		Robots []struct {
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
			NodeUID   string `json:"node_uid,omitempty"`
		} `json:"robots"`
		RequestID string `json:"request_id,omitempty"`
	}
	if json.Unmarshal(data, &pose) != nil ||
		pose.Action != "stop" && pose.Action != "roll_call_status" && pose.Action != "roll_call_stop" {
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

// list reads every page of a list: by the continue token, the registry's next, a storage listing's marker, the measured
// paths' cursor, or the offset where the answer counts a total (what the database keeps). A caller who asks for a page gets that page.
func (c *client) list(ctx context.Context, address string, query url.Values) (any, error) {
	query = maps.Clone(query)
	if query == nil {
		query = url.Values{}
	}
	onePage := query.Has("limit") || query.Has("offset") || query.Has("cursor") || query.Has("maxKeys")
	var first any
	var rows []any
	for {
		answer, err := c.call(ctx, http.MethodGet, withQuery(address, query), nil)
		if err != nil {
			return nil, err
		}
		if first == nil {
			first = answer
		}
		page, isList := items(answer)
		object, isObject := answer.(map[string]any)
		if onePage || !isList || !isObject {
			return first, nil
		}
		rows = append(rows, page...)
		switch {
		case text(answer, "continue") != "":
			query.Set("continue", text(answer, "continue"))
		case text(answer, "metadata.continue") != "":
			query.Set("continue", text(answer, "metadata.continue"))
		case text(answer, "next") != "":
			query.Set("last", text(answer, "next"))
		case text(answer, "is_truncated") == "true":
			query.Set("marker", text(answer, "next_marker"))
		case text(answer, "nextCursor") != "":
			query.Set("cursor", text(answer, "nextCursor"))
		case object["kind"] == nil && len(page) > 0 && number(answer, "total") > len(rows):
			query.Set("offset", strconv.Itoa(len(rows)))
		default:
			setItems(first, rows)
			return first, nil
		}
	}
}
