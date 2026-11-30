package components

import (
	"net/url"
	"strconv"
)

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
