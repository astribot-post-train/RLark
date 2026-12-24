// Package mediamtx is the client of the MediaMTX that serves the robots' cameras over WHEP.
package mediamtx

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Client asks MediaMTX's WHEP endpoint as Reader and its API as Control.
type Client struct {
	Reader, Control Endpoint
	HTTP            *http.Client
}

type Endpoint struct {
	Origin         *url.URL
	User, Password string
}

// SDPLimit is the most bytes an offer or an answer has.
const SDPLimit = 64 << 10

func (c Client) request(ctx context.Context, endpoint Endpoint, method, path string, sdp []byte) (*http.Response, error) {
	target := *endpoint.Origin
	target.Path = path
	req, err := http.NewRequestWithContext(ctx, method, target.String(), bytes.NewReader(sdp))
	if err != nil {
		return nil, err
	}
	if method == http.MethodPost && sdp != nil {
		req.Header.Set("Content-Type", "application/sdp")
	}
	req.SetBasicAuth(endpoint.User, endpoint.Password)
	return c.HTTP.Do(req)
}

// DrainSessions disconnects every reader, an error while any is left.
func (c Client) DrainSessions(ctx context.Context) error {
	for range 4 {
		ids, err := c.sessions(ctx)
		if err != nil || len(ids) == 0 {
			return err
		}
		for _, id := range ids {
			response, err := c.request(ctx, c.Control, http.MethodPost, "/v3/webrtc/sessions/kick/"+id.String(), nil)
			if err != nil {
				return fmt.Errorf("MediaMTX session removal request failed")
			}
			_ = response.Body.Close()
			if !slices.Contains([]int{http.StatusOK, http.StatusNoContent, http.StatusNotFound}, response.StatusCode) {
				return fmt.Errorf("MediaMTX session removal returned HTTP %d", response.StatusCode)
			}
		}
	}
	return fmt.Errorf("MediaMTX still has sessions after reconciliation")
}

func (c Client) sessions(ctx context.Context) ([]uuid.UUID, error) {
	response, err := c.request(ctx, c.Control, http.MethodGet, "/v3/webrtc/sessions/list", nil)
	if err != nil {
		return nil, fmt.Errorf("MediaMTX session listing request failed")
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("MediaMTX session listing returned HTTP %d", response.StatusCode)
	}
	var page struct {
		ItemCount *int `json:"itemCount"`
		Items     []struct {
			ID uuid.UUID `json:"id"`
		} `json:"items"`
	}
	// An answer without a count does not say that there are no sessions.
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&page); err != nil || page.ItemCount == nil {
		return nil, fmt.Errorf("MediaMTX returned an invalid session listing")
	}
	ids := make([]uuid.UUID, 0, len(page.Items))
	for _, item := range page.Items {
		ids = append(ids, item.ID)
	}
	return ids, nil
}

// Session is what MediaMTX made of an offer: its private URL, and the SDP answer, nil for one that cannot be used.
type Session struct {
	Location string
	Answer   []byte
}

// Offer posts the offer for the stream until MediaMTX creates the session or ctx ends; else nil and the status to
// answer.
func (c Client) Offer(ctx context.Context, stream string, offer []byte) (*Session, int) {
	path := stream + "/whep"
	for {
		result, err := c.request(ctx, c.Reader, http.MethodPost, path, offer)
		if err != nil {
			return nil, http.StatusBadGateway
		}
		if result.StatusCode == http.StatusCreated {
			return createdSession(path, result)
		}
		_ = result.Body.Close()
		if result.StatusCode != http.StatusNotFound {
			return nil, http.StatusBadGateway
		}
		select {
		case <-ctx.Done():
			return nil, http.StatusServiceUnavailable
		case <-time.After(250 * time.Millisecond):
		}
	}
}

var locationSegment = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")

// createdSession checks the session's URL against the stream that was asked for, also on the same origin.
func createdSession(path string, result *http.Response) (*Session, int) {
	defer func() { _ = result.Body.Close() }()
	session := &Session{Location: result.Header.Get("Location")}
	segment, ok := strings.CutPrefix(session.Location, path+"/")
	if !ok || !locationSegment.MatchString(segment) {
		return nil, http.StatusBadGateway
	}
	answer, err := io.ReadAll(io.LimitReader(result.Body, SDPLimit+1))
	contentType, _, _ := mime.ParseMediaType(result.Header.Get("Content-Type"))
	if err == nil && contentType == "application/sdp" && len(answer) > 0 && len(answer) <= SDPLimit {
		session.Answer = answer
	}
	return session, http.StatusCreated
}

// End ends the session at the location, and says whether it is gone.
func (c Client) End(ctx context.Context, location string) bool {
	result, err := c.request(ctx, c.Reader, http.MethodDelete, location, nil)
	if err != nil {
		return false
	}
	_ = result.Body.Close()
	return slices.Contains([]int{http.StatusOK, http.StatusNoContent, http.StatusNotFound, http.StatusGone}, result.StatusCode)
}
