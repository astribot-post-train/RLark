package gateway

import (
	"cmp"
	"context"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"
)

// pageOptions is a list request's page: limit (1 to 500, else the default) and continue. On a bad limit it has
// answered.
func pageOptions(c *gin.Context, limit int64) (metav1.ListOptions, bool) {
	if raw := c.Query("limit"); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 1 || parsed > 500 {
			respondError(c, http.StatusBadRequest, CodeInvalidRequest, "limit must be between 1 and 500")
			return metav1.ListOptions{}, false
		}
		limit = parsed
	}
	return metav1.ListOptions{Limit: limit, Continue: c.Query("continue")}, true
}

// offsetPage is a page of a list that is read whole; its continue is the offset of the next one.
type offsetPage struct{ offset, limit int }

// offsetPageOf is the page the request asks for. On a bad limit or continue it has answered.
func offsetPageOf(c *gin.Context, limit int64) (offsetPage, bool) {
	options, ok := pageOptions(c, limit)
	if !ok {
		return offsetPage{}, false
	}
	offset, err := strconv.Atoi(cmp.Or(options.Continue, "0"))
	if err != nil || offset < 0 {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "invalid continue")
		return offsetPage{}, false
	}
	return offsetPage{offset: offset, limit: int(options.Limit)}, true
}

func respondOffsetPage[T any](c *gin.Context, page offsetPage, items []T) {
	start := min(page.offset, len(items))
	end := min(start+page.limit, len(items))
	next := ""
	if end < len(items) {
		next = strconv.Itoa(end)
	}
	c.JSON(http.StatusOK, gin.H{"items": items[start:end], "continue": next, "totalMatched": len(items)})
}

// listAllPages is every object of the resource, read a page at a time.
func listAllPages(ctx context.Context, resource dynamic.ResourceInterface) ([]unstructured.Unstructured, error) {
	var all []unstructured.Unstructured
	continueToken := ""
	for {
		page, err := resource.List(ctx, metav1.ListOptions{Limit: 500, Continue: continueToken})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		continueToken = page.GetContinue()
		if continueToken == "" {
			return all, nil
		}
	}
}
