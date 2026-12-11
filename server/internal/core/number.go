package core

import "strings"

// NormalizeNumber convierte un número a E.164. Los números mexicanos de 10
// dígitos reciben el prefijo +52.
func NormalizeNumber(raw string) (string, error) {
	bad := Errorf("invalid_number", "número inválido")
	s := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', ' ', '-', '.', '(', ')':
			return -1
		}
		return r
	}, raw)
	intl := strings.HasPrefix(s, "+")
	s = strings.TrimPrefix(s, "+")
	if s == "" {
		return "", bad
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return "", bad
		}
	}
	if !intl {
		switch {
		case strings.HasPrefix(s, "00"):
			s = s[2:]
		case len(s) == 13 && (strings.HasPrefix(s, "044") || strings.HasPrefix(s, "045")):
			s = "52" + s[3:]
		case len(s) == 10:
			s = "52" + s
		case len(s) == 12 && strings.HasPrefix(s, "52"):
		case len(s) == 13 && strings.HasPrefix(s, "521"):
		default:
			return "", bad
		}
	}
	if len(s) == 13 && strings.HasPrefix(s, "521") { // formato móvil anterior a 2019
		s = "52" + s[3:]
	}
	if len(s) < 8 || len(s) > 15 || s[0] == '0' {
		return "", bad
	}
	if strings.HasPrefix(s, "52") && (len(s) != 12 || s[2] < '2') {
		return "", bad
	}
	return "+" + s, nil
}
