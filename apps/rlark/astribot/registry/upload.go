package registry

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// uploadChunk is how much of a blob one request carries: a registry answers each within its minute even over a
// site's slow uplink, where a blob of megabytes in one request does not reach it in that time.
const uploadChunk = 256 << 10

// uploadRetries is how many times in a row a chunk is asked about and sent again.
const uploadRetries = 5

// startUpload is where an upload to repository goes.
func (c *Client) startUpload(ctx context.Context, repository string) (*url.URL, error) {
	response, err := c.do(ctx, http.MethodPost, "/v2/"+repository+"/blobs/uploads/", nil, 0, http.StatusAccepted)
	if err != nil {
		return nil, err
	}
	_ = response.Body.Close()
	return response.Location()
}

// finish closes the upload at location as the blob of digest, with the rest of it as body.
func (c *Client) finish(ctx context.Context, location *url.URL, digest string, body io.Reader, size int64) error {
	target := *location
	query := target.Query()
	query.Set("digest", digest)
	target.RawQuery = query.Encode()
	response, err := c.do(ctx, http.MethodPut, target.String(), body, size, http.StatusCreated, "Content-Type", "application/octet-stream")
	if err == nil {
		_ = response.Body.Close()
	}
	return err
}

// pushBlob uploads data in chunks (PATCH each, PUT with its digest last) unless the repository has it. A chunk that
// is not answered (the uplink busy with others' pushes) is asked about: the upload goes on from what the registry has
// of it, a few times.
func (c *Client) pushBlob(ctx context.Context, repository string, data []byte) (string, error) {
	blob := Digest(data)
	if held, err := c.has(ctx, "/v2/"+repository+"/blobs/"+blob); err != nil || held {
		return blob, err
	}
	location, err := c.startUpload(ctx, repository)
	if err != nil {
		return "", err
	}
	for start, failures := 0, 0; start < len(data); {
		end := min(start+uploadChunk, len(data))
		next, err := c.sendChunk(ctx, location, data[start:end], start)
		if err == nil {
			location, start, failures = next, end, 0
			continue
		}
		if failures++; failures > uploadRetries || ctx.Err() != nil {
			return "", err
		}
		if location, start, err = c.uploaded(ctx, location); err != nil {
			return "", err
		}
	}
	return blob, c.finish(ctx, location, blob, nil, 0)
}

// sendChunk sends the bytes of a blob from start on to the upload at location and says where the upload goes on.
func (c *Client) sendChunk(ctx context.Context, location *url.URL, chunk []byte, start int) (*url.URL, error) {
	response, err := c.do(ctx, http.MethodPatch, location.String(), bytes.NewReader(chunk), int64(len(chunk)), http.StatusAccepted,
		"Content-Type", "application/octet-stream", "Content-Range", fmt.Sprintf("%d-%d", start, start+len(chunk)-1))
	if err != nil {
		return nil, err
	}
	_ = response.Body.Close()
	return response.Location()
}

// uploaded asks how far the upload at location has come: where it goes on, and how many bytes the registry has.
func (c *Client) uploaded(ctx context.Context, location *url.URL) (*url.URL, int, error) {
	state, err := c.do(ctx, http.MethodGet, location.String(), nil, 0, http.StatusNoContent)
	if err != nil {
		return nil, 0, err
	}
	_ = state.Body.Close()
	next, err := state.Location()
	if err != nil {
		return nil, 0, err
	}
	// Range is 0-<last byte it has>. A registry says 0-0 of an upload that has nothing yet (distribution's), as of
	// one byte: no chunk is one byte but a blob of one, so 0-0 is nothing.
	_, last, _ := strings.Cut(state.Header.Get("Range"), "-")
	if have, _ := strconv.Atoi(last); have > 0 {
		return next, have + 1, nil
	}
	return next, 0, nil
}
