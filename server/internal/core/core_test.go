package core

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNormalizeNumber(t *testing.T) {
	ok := map[string]string{
		"5512345678":       "+525512345678",
		"(55) 1234-5678":   "+525512345678",
		"525512345678":     "+525512345678",
		"+52 55 1234 5678": "+525512345678",
		"+5215512345678":   "+525512345678",
		"5215512345678":    "+525512345678",
		"0445512345678":    "+525512345678",
		"0455512345678":    "+525512345678",
		"0014155550123":    "+14155550123",
		"00525512345678":   "+525512345678",
		"+14155550123":     "+14155550123",
		"+34 600.000.000":  "+34600000000",
	}
	for in, want := range ok {
		if got, err := NormalizeNumber(in); err != nil || got != want {
			t.Errorf("NormalizeNumber(%q) = %q, %v; quería %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "+", "12345", "TELCEL", "55123456789", "0512345678", "+52551234567",
		"+0123456789", "+1234567890123456", "55+12345678", "++525512345678", "٥٥١٢٣٤٥٦٧٨"} {
		if got, err := NormalizeNumber(in); err == nil {
			t.Errorf("NormalizeNumber(%q) = %q; quería error", in, got)
		}
	}
}

func TestCountParts(t *testing.T) {
	cases := []struct {
		text string
		want int
	}{
		{"", 1}, {strings.Repeat("a", 160), 1}, {strings.Repeat("a", 161), 2},
		{strings.Repeat("a", 1530), 10}, {strings.Repeat("a", 1531), 11},
		{strings.Repeat("€", 80), 1}, {strings.Repeat("€", 81), 2},
		{strings.Repeat("€", 153), 3}, // 76 por parte: no se divide un carácter doble
		{strings.Repeat("ñ", 160), 1}, {strings.Repeat("á", 70), 1}, {strings.Repeat("á", 71), 2},
		{strings.Repeat("😀", 35), 1}, {strings.Repeat("😀", 36), 2}, {strings.Repeat("á", 670), 10},
	}
	for _, c := range cases {
		if got := CountParts(c.text); got != c.want {
			t.Errorf("CountParts(%d runas de %.4q) = %d; quería %d", len([]rune(c.text)), c.text, got, c.want)
		}
	}
}

func TestCanMove(t *testing.T) {
	all := []Status{Queued, Dispatched, Sent, Delivered, Failed, Expired}
	allowed := map[Status][]Status{
		Queued:     {Dispatched, Sent, Delivered, Failed, Expired},
		Dispatched: {Sent, Delivered, Failed, Expired},
		Sent:       {Delivered, Failed},
	}
	for _, from := range all {
		for _, to := range all {
			want := false
			for _, a := range allowed[from] {
				want = want || a == to
			}
			if got := CanMove(from, to); got != want {
				t.Errorf("CanMove(%s, %s) = %v", from, to, got)
			}
		}
	}
}

func TestIsOptOut(t *testing.T) {
	kw := ParseKeywords("STOP, baja,ALTO")
	for _, s := range []string{"STOP", "stop", " Baja. ", "¡Alto!", "bája"} {
		if !IsOptOut(s, kw) {
			t.Errorf("%q debería ser baja", s)
		}
	}
	for _, s := range []string{"", "...", "¿Cuándo es la baja?", "no stop", "OK"} {
		if IsOptOut(s, kw) {
			t.Errorf("%q no debería ser baja", s)
		}
	}
	if IsOptOut("STOP", ParseKeywords("")) || IsOptOut("", ParseKeywords(" , ")) {
		t.Error("sin palabras clave no hay bajas")
	}
}

func TestTimeJSON(t *testing.T) {
	var v Time
	if err := json.Unmarshal([]byte(`"2026-12-10T12:00:00-06:00"`), &v); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(v)
	if string(b) != `"2026-12-10T18:00:00.000Z"` {
		t.Errorf("got %s", b)
	}
	if json.Unmarshal([]byte(`"ayer"`), &v) == nil {
		t.Error("quería error")
	}
}

func TestTokens(t *testing.T) {
	a, b := NewToken(APIKeyPrefix), NewToken(APIKeyPrefix)
	if a == b || len(a) != 4+43 || len(HashToken(a)) != 32 {
		t.Errorf("tokens inválidos: %d", len(a))
	}
	if m := MaskNumber("+525512345678"); m != "*********5678" {
		t.Error(m)
	}
}
