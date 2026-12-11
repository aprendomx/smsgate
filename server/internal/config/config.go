// Package config lee la configuración de las variables de entorno.
package config

import (
	"fmt"
	"log/slog"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aprendomx/smsgate/server/internal/core"
)

// Config es la configuración del servidor y del CLI.
type Config struct {
	DB             string         // SMSGATE_DB
	Listen         string         // SMSGATE_LISTEN
	PublicURL      string         // SMSGATE_PUBLIC_URL
	RatePerMin     int            // SMSGATE_RATE_PER_MIN
	MessageTTL     time.Duration  // SMSGATE_MESSAGE_TTL
	OptOutKeywords []string       // SMSGATE_OPTOUT_KEYWORDS
	AllowPrivate   bool           // SMSGATE_WEBHOOK_ALLOW_PRIVATE
	TrustedProxies []netip.Prefix // SMSGATE_TRUSTED_PROXIES
	LogLevel       slog.Level     // SMSGATE_LOG_LEVEL
}

// Load lee y valida la configuración.
func Load() (Config, error) {
	c := Config{
		DB:             get("SMSGATE_DB", "smsgate.db"),
		Listen:         get("SMSGATE_LISTEN", "127.0.0.1:8080"),
		PublicURL:      strings.TrimRight(get("SMSGATE_PUBLIC_URL", ""), "/"),
		OptOutKeywords: core.ParseKeywords(get("SMSGATE_OPTOUT_KEYWORDS", "STOP,BAJA,ALTO")),
	}
	var err error
	if c.RatePerMin, err = strconv.Atoi(get("SMSGATE_RATE_PER_MIN", "10")); err != nil || c.RatePerMin < 1 {
		return c, fmt.Errorf("SMSGATE_RATE_PER_MIN debe ser un entero mayor que 0")
	}
	if c.MessageTTL, err = time.ParseDuration(get("SMSGATE_MESSAGE_TTL", "24h")); err != nil || c.MessageTTL < time.Minute {
		return c, fmt.Errorf("SMSGATE_MESSAGE_TTL debe ser una duración de al menos 1m, por ejemplo 24h")
	}
	if c.AllowPrivate, err = strconv.ParseBool(get("SMSGATE_WEBHOOK_ALLOW_PRIVATE", "false")); err != nil {
		return c, fmt.Errorf("SMSGATE_WEBHOOK_ALLOW_PRIVATE debe ser 1 o 0")
	}
	if err = c.LogLevel.UnmarshalText([]byte(get("SMSGATE_LOG_LEVEL", "info"))); err != nil {
		return c, fmt.Errorf("SMSGATE_LOG_LEVEL debe ser debug, info, warn o error")
	}
	for _, p := range strings.Split(get("SMSGATE_TRUSTED_PROXIES", "127.0.0.0/8,::1/128"), ",") {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		pre, err := netip.ParsePrefix(p)
		if err != nil {
			return c, fmt.Errorf("SMSGATE_TRUSTED_PROXIES debe ser una lista de redes CIDR")
		}
		c.TrustedProxies = append(c.TrustedProxies, pre)
	}
	if c.PublicURL != "" {
		u, err := url.Parse(c.PublicURL)
		if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
			return c, fmt.Errorf("SMSGATE_PUBLIC_URL debe ser una URL como https://sms.example.com")
		}
	}
	return c, nil
}

// get distingue una variable vacía, que es un valor válido, de una ausente.
func get(name, def string) string {
	if v, ok := os.LookupEnv(name); ok {
		return v
	}
	return def
}
