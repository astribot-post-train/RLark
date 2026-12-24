package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
	"k8s.io/utils/lru"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
)

var (
	repositoryPattern = regexp.MustCompile(`^[a-z0-9]+(?:(?:[._]|__|[-]+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:[._]|__|[-]+)[a-z0-9]+)*)*$`)
	tagPattern        = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)
)

const (
	browsePageSize    = 50
	detailConcurrency = 4
	imageCacheEntries = 4096
)

// Browser shows what the registries of the allowed hosts hold, read-only.
type Browser struct {
	// AllowedHosts are exact authorities (host[:port]) and CIDRs of IP addresses.
	AllowedHosts []string
	HTTP         *http.Client
	// images caches image metadata by registry, repository and manifest digest: a digest is a content address, so an
	// entry never goes stale; tags are resolved every time.
	images *lru.Cache
}

// NewBrowser asks the registries without a proxy and follows no redirect: the account is for the registry alone.
func NewBrowser(allowedHosts []string) *Browser {
	return &Browser{AllowedHosts: allowedHosts, images: lru.New(imageCacheEntries), HTTP: &http.Client{
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true},
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Account is a registry (host[:port]) and who asks it.
type Account struct{ Registry, Username, Password string }

// Page is a page of a list, and the cursor of the next one, "" for the last.
type Page[T any] struct {
	Items []T    `json:"items"`
	Next  string `json:"next"`
}

func (b *Browser) request(ctx context.Context, account Account, method, path string, query url.Values) (*http.Response, error) {
	address, err := url.Parse("https://" + account.Registry)
	// A host that is the whole of what was given leaves no user, path, query or fragment beside it.
	if err != nil || address.Host != account.Registry || address.Hostname() == "" ||
		!hostAllowed(b.AllowedHosts, account.Registry, address.Hostname()) {
		return nil, errors.New("registry browsing is not enabled for this address")
	}
	address.Path = path
	address.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(ctx, method, address.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("build registry request: %w", err)
	}
	request.SetBasicAuth(account.Username, account.Password)
	request.Header.Set("Accept", ManifestTypes)
	return b.HTTP.Do(request)
}

// hostAllowed accepts exact authorities and IP literals in explicitly configured CIDRs.
// It never resolves hostnames for CIDR matching.
func hostAllowed(allowed []string, authority, hostname string) bool {
	if slices.Contains(allowed, authority) {
		return true
	}
	address, err := netip.ParseAddr(hostname)
	if err != nil || address.Zone() != "" {
		return false
	}
	return slices.ContainsFunc(allowed, func(item string) bool {
		prefix, err := netip.ParsePrefix(item)
		return err == nil && prefix.Contains(address)
	})
}

// answerRefusal is why a registry's answer is of no use, nil for a 200; the answer is then closed.
func answerRefusal(response *http.Response, err error) *refuse.Refusal {
	if err != nil {
		return refuse.Unavailable("registry unavailable or browsing not enabled; check Gateway allowlist, network and TLS trust")
	}
	if response.StatusCode == http.StatusOK {
		return nil
	}
	_ = response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		return refuse.Unavailable("registry authentication or permission denied; token authentication is not supported")
	}
	return refuse.Unavailable("registry request failed or operation is unsupported")
}

func validRepository(value string) bool {
	return len(value) <= 255 && repositoryPattern.MatchString(value)
}

func invalidQuery(message string) *refuse.Refusal {
	return refuse.New(http.StatusBadRequest, refuse.InvalidQuery, message)
}

// Repositories is the page of the registry's catalog after last.
func (b *Browser) Repositories(ctx context.Context, account Account, last string) (Page[string], *refuse.Refusal) {
	if last != "" && !validRepository(last) {
		return Page[string]{}, invalidQuery("invalid repository cursor")
	}
	return b.page(ctx, account, last, nameList{path: "/v2/_catalog", key: "repositories", label: "catalog", valid: validRepository})
}

// Tags is the page of the repository's tags after last.
func (b *Browser) Tags(ctx context.Context, account Account, repository, last string) (Page[string], *refuse.Refusal) {
	if !validRepository(repository) || (last != "" && !tagPattern.MatchString(last)) {
		return Page[string]{}, invalidQuery("invalid repository or tag cursor")
	}
	return b.page(ctx, account, last, nameList{
		path: "/v2/" + repository + "/tags/list", key: "tags", label: "tags", valid: tagPattern.MatchString, mayBeAbsent: true,
	})
}

// nameList is a list of names a registry serves in pages: the catalog's repositories or a repository's tags.
type nameList struct {
	path, key, label string
	valid            func(name string) bool
	// mayBeAbsent reads a 404 or a null list as empty: a repository whose images were only pushed by digest has no tags.
	mayBeAbsent bool
}

// page reads the list after last: at most browsePageSize valid names, and the last of them as the next cursor where the
// registry says there is more.
func (b *Browser) page(ctx context.Context, account Account, last string, list nameList) (Page[string], *refuse.Refusal) {
	query := url.Values{"n": {strconv.Itoa(browsePageSize)}}
	if last != "" {
		query.Set("last", last)
	}
	response, err := b.request(ctx, account, http.MethodGet, list.path, query)
	if list.mayBeAbsent && err == nil && response.StatusCode == http.StatusNotFound {
		_ = response.Body.Close()
		return Page[string]{Items: []string{}}, nil
	}
	if refused := answerRefusal(response, err); refused != nil {
		return Page[string]{}, refused
	}
	defer func() { _ = response.Body.Close() }()
	names, err := list.decode(response.Body)
	if err != nil {
		return Page[string]{}, refuse.Unavailable("invalid registry " + list.label + " response")
	}
	if !strings.Contains(response.Header.Get("Link"), `rel="next"`) {
		return Page[string]{Items: names}, nil
	}
	if len(names) == 0 || names[len(names)-1] == last {
		return Page[string]{}, refuse.Unavailable("invalid registry " + list.label + " cursor")
	}
	return Page[string]{Items: names, Next: names[len(names)-1]}, nil
}

func (list nameList) decode(body io.Reader) ([]string, error) {
	var data map[string]json.RawMessage
	if err := json.NewDecoder(io.LimitReader(body, 1<<20)).Decode(&data); err != nil {
		return nil, err
	}
	var names []string
	if err := json.Unmarshal(data[list.key], &names); err != nil {
		return nil, err
	}
	if names == nil && list.mayBeAbsent {
		return []string{}, nil
	}
	invalid := func(name string) bool { return !list.valid(name) }
	if names == nil || len(names) > browsePageSize || slices.ContainsFunc(names, invalid) {
		return nil, errors.New("not a page of names")
	}
	return names, nil
}

// TagDigest is the digest of the manifest a tag names.
func (b *Browser) TagDigest(ctx context.Context, account Account, repository, tag string) (string, *refuse.Refusal) {
	if !validRepository(repository) || !tagPattern.MatchString(tag) {
		return "", invalidQuery("invalid repository or tag")
	}
	response, err := b.request(ctx, account, http.MethodHead, "/v2/"+repository+"/manifests/"+tag, nil)
	if refused := answerRefusal(response, err); refused != nil {
		return "", refused
	}
	_ = response.Body.Close()
	digest := response.Header.Get("Docker-Content-Digest")
	if !ValidDigest(digest) {
		return "", refuse.Unavailable("registry did not return a supported manifest digest")
	}
	return digest, nil
}

// TagDetails is Tags with the image each tag names; one that cannot be read says so by itself.
func (b *Browser) TagDetails(ctx context.Context, account Account, repository, last string) (Page[TagDetail], *refuse.Refusal) {
	tags, refused := b.Tags(ctx, account, repository, last)
	if refused != nil {
		return Page[TagDetail]{}, refused
	}
	details := make([]TagDetail, len(tags.Items))
	var group errgroup.Group
	group.SetLimit(detailConcurrency)
	for i, tag := range tags.Items {
		group.Go(func() error {
			details[i] = b.describe(ctx, account, repository, tag)
			return nil
		})
	}
	_ = group.Wait()
	if ctx.Err() != nil {
		return Page[TagDetail]{}, refuse.Unavailable("registry request canceled")
	}
	return Page[TagDetail]{Items: details, Next: tags.Next}, nil
}

func (b *Browser) describe(ctx context.Context, account Account, repository, tag string) TagDetail {
	read := func(ctx context.Context, path string) (*http.Response, error) {
		response, err := b.request(ctx, account, http.MethodGet, path, nil)
		if refused := answerRefusal(response, err); refused != nil {
			return nil, refused
		}
		return response, nil
	}
	manifest, err := FetchManifest(ctx, read, repository, tag, "")
	if err != nil {
		return TagDetail{Tag: tag, Error: "unavailable"}
	}
	key := account.Registry + "/" + repository + "@" + manifest.Digest
	cached, found := b.images.Get(key)
	info, _ := cached.(ImageInfo)
	if !found {
		if info, err = ResolveImageInfo(ctx, read, repository, manifest); err != nil {
			return TagDetail{Tag: tag, Digest: manifest.Digest, Error: "unavailable"}
		}
		b.images.Add(key, info)
	}
	detail := TagDetail{Tag: tag, Digest: manifest.Digest, Size: info.Size, Platforms: info.Platforms}
	if info.Created != nil {
		detail.Created = info.Created.UTC().Format(time.RFC3339)
	}
	return detail
}
