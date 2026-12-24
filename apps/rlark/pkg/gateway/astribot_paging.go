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

	"github.com/rlinf/rlark/apps/rlark/astribot/typedobject"
)

// pageOptions is a list request's page: limit (1 to 500, else the default) and continue. On a bad limit it has
// answered.
func pageOptions(c *gin.Context, limit int64) (metav1.ListOptions, bool) {
	limit, ok := queryLimit(c, limit, 500)
	if !ok {
		respondError(c, http.StatusBadRequest, CodeInvalidRequest, "limit must be between 1 and 500")
		return metav1.ListOptions{}, false
	}
	return metav1.ListOptions{Limit: limit, Continue: c.Query("continue")}, true
}

// queryLimit is the request's limit, else the default; false for one that is not 1 to most.
func queryLimit(c *gin.Context, byDefault, most int64) (int64, bool) {
	raw := c.Query("limit")
	if raw == "" {
		return byDefault, true
	}
	limit, err := strconv.ParseInt(raw, 10, 64)
	return limit, err == nil && limit >= 1 && limit <= most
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

// pageOf is the page's items, none past the end of the list, and the offset of the next page, 0 when there is none.
func pageOf[T any](page offsetPage, items []T) (shown []T, next int) {
	start := min(page.offset, len(items))
	end := min(start+page.limit, len(items))
	if end < len(items) {
		next = end
	}
	return items[start:end], next
}

func respondOffsetPage[T any](c *gin.Context, page offsetPage, items []T) {
	shown, next := pageOf(page, items)
	token := ""
	if next > 0 {
		token = strconv.Itoa(next)
	}
	c.JSON(http.StatusOK, gin.H{"items": shown, "continue": token, "totalMatched": len(items)})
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

// everyObject is every object of the resource in its API type.
func everyObject[T any](ctx context.Context, resource dynamic.ResourceInterface) ([]T, error) {
	objects, err := listAllPages(ctx, resource)
	if err != nil {
		return nil, err
	}
	return typedobject.DecodeAll[T](objects)
}
