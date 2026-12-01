package dashboard

import (
	"net/http"
	"net/url"
	"testing"
)

func TestParsePage(t *testing.T) {
	req := &http.Request{URL: &url.URL{RawQuery: "limit=10&offset=20"}}
	p := ParsePage(req)
	if p.Limit != 10 || p.Offset != 20 {
		t.Fatalf("got %+v", p)
	}

	req = &http.Request{URL: &url.URL{RawQuery: "page=3&pageSize=15"}}
	p = ParsePage(req)
	if p.Limit != 15 || p.Offset != 30 || p.Page != 3 {
		t.Fatalf("page mode: %+v", p)
	}
}

func TestSlice(t *testing.T) {
	items := []int{1, 2, 3, 4, 5, 6, 7}
	p := PageParams{Limit: 3, Offset: 2}
	out, meta := Slice(items, p)
	if len(out) != 3 || out[0] != 3 || meta.Total != 7 {
		t.Fatalf("slice: %v meta=%+v", out, meta)
	}
}
