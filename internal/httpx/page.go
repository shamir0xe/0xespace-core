package httpx

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
)

const (
	defaultPageSize = 20
	maxPageSize     = 100
)

// PageParams are the validated ?page=&page_size= query parameters.
type PageParams struct {
	Page     int
	PageSize int
}

func (p PageParams) Offset() int { return (p.Page - 1) * p.PageSize }

// Page is the envelope of every paginated list response.
type Page[T any] struct {
	Items    []T   `json:"items"`
	Page     int   `json:"page"`
	PageSize int   `json:"page_size"`
	Total    int64 `json:"total"`
}

func NewPage[T any](items []T, p PageParams, total int64) Page[T] {
	if items == nil {
		items = []T{}
	}
	return Page[T]{Items: items, Page: p.Page, PageSize: p.PageSize, Total: total}
}

// BindPage parses the pagination query and writes a 400 on invalid values.
func BindPage(c *gin.Context) (PageParams, bool) {
	p := PageParams{Page: 1, PageSize: defaultPageSize}
	var err error
	if v := c.Query("page"); v != "" {
		if p.Page, err = strconv.Atoi(v); err != nil || p.Page < 1 {
			Abort(c, NewError(http.StatusBadRequest, ErrInvalidRequest.Code, "page must be a positive integer"))
			return p, false
		}
	}
	if v := c.Query("page_size"); v != "" {
		if p.PageSize, err = strconv.Atoi(v); err != nil || p.PageSize < 1 || p.PageSize > maxPageSize {
			Abort(c, NewError(http.StatusBadRequest, ErrInvalidRequest.Code, "page_size must be between 1 and 100"))
			return p, false
		}
	}
	return p, true
}
