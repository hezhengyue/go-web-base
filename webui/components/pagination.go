package components

import (
	"net/url"
	"sort"
	"strconv"
)

// PageLink is one entry of the compact pagination window.
type PageLink struct {
	Page     int
	Label    string
	Current  bool
	Ellipsis bool
}

// PaginationWindow keeps the first/last page, the current page and its two
// neighbours, plus Previous/Next. Gaps become an ellipsis.
func PaginationWindow(page, totalPages int) []PageLink {
	if totalPages < 1 {
		totalPages = 1
	}
	if page < 1 {
		page = 1
	}
	if page > totalPages {
		page = totalPages
	}
	numbers := map[int]bool{1: true, totalPages: true, page: true}
	if page > 1 {
		numbers[page-1] = true
	}
	if page > 2 {
		numbers[page-2] = true
	}
	if page < totalPages {
		numbers[page+1] = true
	}
	if page < totalPages-1 {
		numbers[page+2] = true
	}
	ordered := make([]int, 0, len(numbers))
	for p := range numbers {
		ordered = append(ordered, p)
	}
	sort.Ints(ordered)

	links := make([]PageLink, 0, len(ordered)+4)
	if page > 1 {
		links = append(links, PageLink{Page: page - 1, Label: "上一页"})
	}
	prev := 0
	for _, p := range ordered {
		if prev > 0 && p-prev > 1 {
			links = append(links, PageLink{Label: "…", Ellipsis: true})
		}
		links = append(links, PageLink{Page: p, Label: strconv.Itoa(p), Current: p == page})
		prev = p
	}
	if page < totalPages {
		links = append(links, PageLink{Page: page + 1, Label: "下一页"})
	}
	return links
}

// PageURL copies the caller's query values so search and filter conditions
// survive pagination.
func PageURL(action string, values url.Values, page int) string {
	q := url.Values{}
	for k, vs := range values {
		for _, v := range vs {
			q.Add(k, v)
		}
	}
	q.Set("page", strconv.Itoa(page))
	return action + "?" + q.Encode()
}

// ParsePage clamps a page query parameter into [1, max].
func ParsePage(raw string, max int) int {
	p, err := strconv.Atoi(raw)
	if err != nil || p < 1 {
		return 1
	}
	if max > 0 && p > max {
		return max
	}
	return p
}

// PageSizeURL switches the page size and returns to page 1 while preserving
// every other filter parameter.
func PageSizeURL(action string, values url.Values, size int) string {
	q := url.Values{}
	for k, vs := range values {
		if k == "page" || k == "page_size" {
			continue
		}
		for _, v := range vs {
			q.Add(k, v)
		}
	}
	q.Set("page_size", strconv.Itoa(size))
	q.Set("page", "1")
	return action + "?" + q.Encode()
}

// PageRange returns the inclusive 1-based record range shown on this page.
func PageRange(page, pageSize, total int) (int, int) {
	if total <= 0 {
		return 0, 0
	}
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 10
	}
	start := (page-1)*pageSize + 1
	if start > total {
		start = total
	}
	end := page * pageSize
	if end > total {
		end = total
	}
	return start, end
}

// PaginationPage clamps the current page into [1, totalPages].
func PaginationPage(page, totalPages int) int {
	if totalPages < 1 {
		totalPages = 1
	}
	if page < 1 {
		return 1
	}
	if page > totalPages {
		return totalPages
	}
	return page
}

func paginationTotalPages(p PaginationProps) int {
	if p.TotalPages < 1 {
		return 1
	}
	return p.TotalPages
}

func paginationStart(p PaginationProps) int {
	start, _ := PageRange(PaginationPage(p.Page, p.TotalPages), p.PageSize, p.Total)
	return start
}

func paginationEnd(p PaginationProps) int {
	_, end := PageRange(PaginationPage(p.Page, p.TotalPages), p.PageSize, p.Total)
	return end
}

// PaginationFilterHidden returns sorted hidden inputs for filter/pagination
// forms, excluding page and page_size which those forms set themselves.
func PaginationFilterHidden(values map[string][]string) []HiddenInput {
	keys := make([]string, 0, len(values))
	for k := range values {
		if k == "page" || k == "page_size" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]HiddenInput, 0, len(keys))
	for _, k := range keys {
		for _, v := range values[k] {
			out = append(out, HiddenInput{Name: k, Value: v})
		}
	}
	return out
}

// PaginationHidden returns deterministic hidden inputs for the jump form.
// page is supplied by the number input itself; page_size comes from PageSize
// (or from the original query when PageSize is zero).
func PaginationHidden(values map[string][]string, pageSize int) []HiddenInput {
	keys := make([]string, 0, len(values))
	for k := range values {
		if k == "page" || k == "page_size" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]HiddenInput, 0, len(keys)+1)
	for _, k := range keys {
		for _, v := range values[k] {
			out = append(out, HiddenInput{Name: k, Value: v})
		}
	}
	if pageSize > 0 {
		out = append(out, HiddenInput{Name: "page_size", Value: strconv.Itoa(pageSize)})
	} else if vs := values["page_size"]; len(vs) > 0 {
		for _, v := range vs {
			out = append(out, HiddenInput{Name: "page_size", Value: v})
		}
	}
	return out
}
