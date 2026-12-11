package core

import (
	"strings"
	"unicode/utf16"
)

// MaxParts es el máximo de partes que se aceptan por mensaje.
const MaxParts = 10

const (
	gsmBasic = "@£$¥èéùìòÇ\nØø\rÅåΔ_ΦΓΛΩΠΨΣΘΞÆæßÉ !\"#¤%&'()*+,-./0123456789:;<=>?" +
		"¡ABCDEFGHIJKLMNOPQRSTUVWXYZÄÖÑÜ§¿abcdefghijklmnopqrstuvwxyzäöñüà"
	gsmExtended = "\f^{}\\[~]|€"
)

// CountParts calcula en cuántos SMS se divide un texto.
func CountParts(text string) int {
	costs := make([]int, 0, len(text))
	total, gsm := 0, true
	for _, r := range text {
		c := 1
		if strings.ContainsRune(gsmExtended, r) {
			c = 2
		} else if !strings.ContainsRune(gsmBasic, r) {
			gsm = false
			break
		}
		costs = append(costs, c)
		total += c
	}
	single, multi := 160, 153
	if !gsm {
		single, multi = 70, 67
		costs, total = costs[:0], 0
		for _, r := range text {
			c := max(utf16.RuneLen(r), 1)
			costs = append(costs, c)
			total += c
		}
	}
	if total <= single {
		return 1
	}
	parts, cur := 1, 0
	for _, c := range costs { // un carácter doble no se reparte entre dos partes
		if cur+c > multi {
			parts++
			cur = 0
		}
		cur += c
	}
	return parts
}
