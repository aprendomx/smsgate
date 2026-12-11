// Package core contiene las reglas del dominio que no dependen de E/S.
package core

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
	"time"
)

// Error es un error de negocio con un código estable para la API.
type Error struct {
	Code string
	Msg  string
}

func (e *Error) Error() string { return e.Code + ": " + e.Msg }

// Errorf crea un Error con mensaje formateado.
func Errorf(code, format string, a ...any) *Error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, a...)}
}

const timeLayout = "2006-01-02T15:04:05.000Z"

// Time es un instante en milisegundos Unix; en JSON se escribe en RFC 3339 UTC.
type Time int64

// FromTime convierte un time.Time.
func FromTime(t time.Time) Time { return Time(t.UnixMilli()) }

// Std devuelve el time.Time equivalente, en UTC.
func (t Time) Std() time.Time { return time.UnixMilli(int64(t)).UTC() }

func (t Time) String() string { return t.Std().Format(timeLayout) }

// MarshalJSON implementa json.Marshaler.
func (t Time) MarshalJSON() ([]byte, error) { return []byte(`"` + t.String() + `"`), nil }

// UnmarshalJSON implementa json.Unmarshaler. Rechaza null y fechas vacías.
func (t *Time) UnmarshalJSON(b []byte) error {
	p, err := time.Parse(`"`+time.RFC3339Nano+`"`, string(b))
	if err != nil {
		return fmt.Errorf("fecha inválida")
	}
	*t = FromTime(p)
	return nil
}

// Prefijos de los secretos generados.
const (
	PhoneTokenPrefix    = "sgp_"
	APIKeyPrefix        = "sgk_"
	WebhookSecretPrefix = "whsec_"
)

// NewToken genera un secreto con 32 bytes aleatorios.
func NewToken(prefix string) string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // crypto/rand.Read aborta el proceso si falla
	return prefix + base64.RawURLEncoding.EncodeToString(b)
}

// HashToken devuelve el SHA-256 con el que se guarda un secreto.
func HashToken(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// MaskNumber oculta un número para los logs.
func MaskNumber(n string) string {
	if len(n) <= 4 {
		return "****"
	}
	return strings.Repeat("*", len(n)-4) + n[len(n)-4:]
}
