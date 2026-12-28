// Package storagepath parses physical provider paths shared by file routing and signing.
package storagepath

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const Prefix = "storage://"

func ValidBackend(id string) bool {
	if id == "" || id == "." || id == ".." || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

// Parse accepts one optional instance wrapper. Object keys are opaque and
// never cleaned, URL-decoded or resolved relative to another backend.
func Parse(path string) (backend, physical, provider string, ok bool) {
	physical = path
	if rest, scoped := strings.CutPrefix(path, Prefix); scoped {
		backend, physical, ok = strings.Cut(rest, "/")
		if !ok || !ValidBackend(backend) {
			return "", "", "", false
		}
	}
	provider, key, ok := strings.Cut(physical, "://")
	switch provider {
	case "local", "minio", "cos", "tos", "s3", "oss", "ks3", "obs", "dummy":
	default:
		return "", "", "", false
	}
	if !ok || !utf8.ValidString(key) || strings.ContainsAny(key, "\\?#") || strings.IndexFunc(key, unicode.IsControl) >= 0 {
		return "", "", "", false
	}
	for part := range strings.SplitSeq(key, "/") {
		if part == "" || part == "." || part == ".." {
			return "", "", "", false
		}
	}
	return backend, physical, provider, true
}

func ValidObject(path string) bool {
	_, physical, _, ok := Parse(path)
	if !ok {
		return false
	}
	_, key, _ := strings.Cut(physical, "://")
	return strings.Contains(key, "/")
}
