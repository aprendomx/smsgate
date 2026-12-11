package panel

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/aprendomx/smsgate/server/internal/core"
)

const (
	cookieName = "smsgate_panel"
	sessionTTL = 12 * time.Hour
)

type session struct {
	keyID   string
	expires time.Time
}

// sessions guarda las sesiones en memoria, por el hash de su token: reiniciar
// el servidor las cierra todas.
type sessions struct {
	mu   sync.Mutex
	list map[string]session
}

func (s *sessions) add(keyID string) (token string) {
	token = core.NewToken("")
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.list == nil {
		s.list = map[string]session{}
	}
	for k, v := range s.list {
		if time.Now().After(v.expires) {
			delete(s.list, k)
		}
	}
	s.list[string(core.HashToken(token))] = session{keyID, time.Now().Add(sessionTTL)}
	return token
}

func (s *sessions) get(r *http.Request) (session, bool) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return session{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.list[string(core.HashToken(c.Value))]
	return v, ok && time.Now().Before(v.expires)
}

func (s *sessions) remove(r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.list, string(core.HashToken(c.Value)))
	}
}

func cookie(r *http.Request, value string, ttl time.Duration) *http.Cookie {
	return &http.Cookie{
		Name: cookieName, Value: value, Path: "/panel/", MaxAge: int(ttl.Seconds()),
		HttpOnly: true, Secure: !isLocal(r), SameSite: http.SameSiteStrictMode,
	}
}

// isLocal indica si el panel se abrió en la propia máquina, donde no hay HTTPS.
func isLocal(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return host == "localhost" || ip != nil && ip.IsLoopback()
}
