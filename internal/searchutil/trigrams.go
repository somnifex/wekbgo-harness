package searchutil

import (
	"strings"
	"unicode"
)

// TitleTrigrams follows pg_trgm's word boundaries: non-alphanumeric
// characters separate words, and each word receives two leading spaces and
// one trailing space before its rune trigrams are added to the shared set.
func TitleTrigrams(value string) map[string]struct{} {
	words := strings.FieldsFunc(strings.ToLower(value), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	if len(words) == 0 {
		return nil
	}
	grams := make(map[string]struct{})
	for _, word := range words {
		runes := append([]rune{' ', ' '}, []rune(word)...)
		runes = append(runes, ' ')
		for i := 0; i+3 <= len(runes); i++ {
			grams[string(runes[i:i+3])] = struct{}{}
		}
	}
	return grams
}

func TrigramJaccard(left, right map[string]struct{}) float64 {
	if len(left) == 0 || len(right) == 0 {
		return 0
	}
	if len(left) > len(right) {
		left, right = right, left
	}
	intersection := 0
	for gram := range left {
		if _, ok := right[gram]; ok {
			intersection++
		}
	}
	if intersection == 0 {
		return 0
	}
	return float64(intersection) / float64(len(left)+len(right)-intersection)
}
