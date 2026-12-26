// Package acceptencoding chooses a content coding from an Accept-Encoding header.
package acceptencoding

import (
	"strconv"
	"strings"
)

// Pick returns the offered coding that the client weighs highest, the
// earliest offer among equals, or "" to send the content as it is. accept
// holds the values of the Accept-Encoding headers.
func Pick(accept []string, offers ...string) string {
	weights := parse(accept)
	best, name := weights["identity"], ""
	for _, offer := range offers {
		q, ok := weights[offer]
		if !ok {
			q = weights["*"]
		}
		if q > best || (q == best && q > 0 && name == "") {
			best, name = q, offer
		}
	}
	return name
}

// parse maps each coding to its weight, 0 (never) to 1.
func parse(accept []string) map[string]float64 {
	out := map[string]float64{}
	for part := range strings.SplitSeq(strings.Join(accept, ","), ",") {
		coding, params, _ := strings.Cut(part, ";")
		coding = strings.ToLower(strings.TrimSpace(coding))
		if coding == "" {
			continue
		}
		q := 1.0
		if k, v, ok := strings.Cut(params, "="); ok && strings.EqualFold(strings.TrimSpace(k), "q") {
			var err error
			if q, err = strconv.ParseFloat(strings.TrimSpace(v), 64); err != nil || !(q >= 0 && q <= 1) {
				q = 0 // unreadable: do not risk a coding the client cannot take
			}
		}
		out[coding] = q
	}
	return out
}
