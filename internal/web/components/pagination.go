package components

import (
	"net/url"
	"sort"
	"strconv"
)

// PageLink is one entry of the compact pagination window. Ellipsis entries
// carry no page number and are rendered as plain text.
type PageLink struct {
	Page     int
	Label    string
	Current  bool
	Ellipsis bool
}

// PaginationWindow keeps the first/last page, the current page and its two
// neighbours, plus Previous/Next. Gaps become an ellipsis, so a large audit
// log never renders thousands of anchors.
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
	if page < totalPages {
		numbers[page+1] = true
	}
	ordered := make([]int, 0, len(numbers))
	for p := range numbers {
		ordered = append(ordered, p)
	}
	sort.Ints(ordered)

	links := make([]PageLink, 0, len(ordered)+4)
	if page > 1 {
		links = append(links, PageLink{Page: page - 1, Label: "Previous"})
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
		links = append(links, PageLink{Page: page + 1, Label: "Next"})
	}
	return links
}

// PageURL copies the caller's query values so search and filter conditions
// survive pagination. It never accepts a caller-supplied raw path.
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
