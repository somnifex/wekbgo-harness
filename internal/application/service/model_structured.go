package service

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/somnifex/wekbgo/internal/models/api"
)

func responseFormatUnsupported(err error) bool {
	var h *api.HTTPError
	if !errors.As(err, &h) || h.StatusCode != http.StatusBadRequest && h.StatusCode != http.StatusUnprocessableEntity {
		return false
	}
	body := strings.ToLower(h.Body)
	if !strings.Contains(body, "response_format") {
		return false
	}
	for _, code := range []string{"unsupported_parameter", "unknown_parameter", "unsupported_value", "not supported", "does not support", "unrecognized request argument", "unsupported response_format", "not permitted"} {
		if strings.Contains(body, code) {
			return true
		}
	}
	return false
}

// Escape only paired inner quotes in an object string value. Keys, array
// elements and structural delimiters are never synthesized.
func repairObjectQuotes(src string) string {
	if json.Valid([]byte(src)) {
		return src
	}
	var out strings.Builder
	in, value, inner := false, false, false
	var previous byte
	for i := 0; i < len(src); i++ {
		b := src[i]
		if in && b == '\\' {
			if i+1 >= len(src) {
				return src
			}
			out.WriteString(src[i : i+2])
			i++
			continue
		}
		if b == '"' {
			if !in {
				in = true
				value = previous == ':'
			} else {
				next := strings.TrimLeft(src[i+1:], " \t\r\n")
				if value && len(next) > 0 && !strings.ContainsRune(",}]", rune(next[0])) {
					if next[0] == ':' || next[0] == '"' && !inner {
						return src
					}
					inner = !inner
					out.WriteByte('\\')
				} else {
					if inner {
						return src
					}
					in = false
				}
			}
		}
		if !in && !strings.ContainsRune(" \t\r\n", rune(b)) {
			previous = b
		}
		out.WriteByte(b)
	}
	if in || inner || !json.Valid([]byte(out.String())) {
		return src
	}
	return out.String()
}
