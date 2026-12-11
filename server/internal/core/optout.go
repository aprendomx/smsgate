package core

import (
	"strings"
	"unicode"
)

var unaccent = strings.NewReplacer("Á", "A", "É", "E", "Í", "I", "Ó", "O", "Ú", "U", "Ü", "U")

func foldKeyword(s string) string {
	s = strings.TrimFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsPunct(r) })
	return unaccent.Replace(strings.ToUpper(s))
}

// ParseKeywords separa una lista de palabras clave por comas.
func ParseKeywords(list string) []string {
	var out []string
	for _, k := range strings.Split(list, ",") {
		if k = foldKeyword(k); k != "" {
			out = append(out, k)
		}
	}
	return out
}

// IsOptOut indica si el mensaje completo es una de las palabras clave.
func IsOptOut(content string, keywords []string) bool {
	c := foldKeyword(content)
	for _, k := range keywords {
		if c == k {
			return true
		}
	}
	return false
}
