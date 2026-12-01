package dashboard

import (
	"net/http"
	"strconv"
)

// PageParams holds pagination from query string.
// Supports:
//   ?limit=20&offset=40
//   ?page=3&pageSize=20
type PageParams struct {
	Limit  int `json:"limit"`
	Offset int `json:"offset"`
	Page   int `json:"page,omitempty"`
	Total  int `json:"total,omitempty"`
}

// ParsePage reads limit/offset or page/pageSize from the request.
// Defaults: limit=50, offset=0. Max limit=200.
func ParsePage(r *http.Request) PageParams {
	q := r.URL.Query()
	limit := 50
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if v := q.Get("pageSize"); v != "" && q.Get("limit") == "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 200 {
		limit = 200
	}
	if limit < 1 {
		limit = 50
	}

	offset := 0
	if v := q.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			offset = n
		}
	}
	page := 1
	if v := q.Get("page"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			page = n
			if q.Get("offset") == "" {
				offset = (page - 1) * limit
			}
		}
	}

	return PageParams{Limit: limit, Offset: offset, Page: page}
}

// Slice applies pagination to a slice of any type.
func Slice[T any](items []T, p PageParams) ([]T, PageParams) {
	total := len(items)
	p.Total = total
	if p.Offset >= total {
		return []T{}, p
	}
	end := p.Offset + p.Limit
	if end > total {
		end = total
	}
	return items[p.Offset:end], p
}
