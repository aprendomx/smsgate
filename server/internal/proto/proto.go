// Package proto define los mensajes de docs/protocol.md.
package proto

import "github.com/aprendomx/smsgate/server/internal/core"

// Constantes del transporte.
const (
	Subprotocol    = "smsgate.v1"
	MaxFrame       = 64 << 10
	CloseReplaced  = 4001
	CloseRevoked   = 4003
	MaxPollWaitSec = 25
)

// Config lo envía el servidor al conectar.
type Config struct {
	Type          string    `json:"type"`
	Seq           int64     `json:"seq"`
	HeartbeatSec  int       `json:"heartbeat_sec"`
	RatePerMin    int       `json:"rate_per_min"`
	AckTimeoutSec int       `json:"ack_timeout_sec"`
	ServerTime    core.Time `json:"server_time"`
}

// Send pide al teléfono que envíe un SMS.
type Send struct {
	Type      string    `json:"type"`
	Seq       int64     `json:"seq"`
	ID        string    `json:"id"`
	To        string    `json:"to"`
	Content   string    `json:"content"`
	SIM       *int      `json:"sim"`
	ExpiresAt core.Time `json:"expires_at"`
}

// Ack confirma el mensaje con seq == Ref.
type Ack struct {
	Type string `json:"type"`
	Seq  int64  `json:"seq"`
	Ref  int64  `json:"ref"`
}

// Error rechaza de forma definitiva el mensaje con seq == Ref.
type Error struct {
	Type    string `json:"type"`
	Seq     int64  `json:"seq"`
	Ref     int64  `json:"ref"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Status informa el avance de un SMS saliente.
type Status struct {
	Type       string      `json:"type"`
	Seq        int64       `json:"seq"`
	ID         string      `json:"id"`
	Status     core.Status `json:"status"`
	Error      string      `json:"error,omitempty"`
	PartsSent  int         `json:"parts_sent"`
	PartsTotal int         `json:"parts_total"`
	At         core.Time   `json:"at"`
}

// Inbound entrega un SMS recibido.
type Inbound struct {
	Type    string    `json:"type"`
	Seq     int64     `json:"seq"`
	ID      string    `json:"id"`
	From    string    `json:"from"`
	Content string    `json:"content"`
	SIM     *int      `json:"sim"`
	At      core.Time `json:"at"`
}

// SIM describe una tarjeta activa.
type SIM struct {
	ID      int     `json:"id"`
	Slot    int     `json:"slot"`
	Carrier string  `json:"carrier"`
	Number  *string `json:"number"`
}

// Heartbeat informa el estado del teléfono.
type Heartbeat struct {
	Type       string `json:"type"`
	Seq        int64  `json:"seq"`
	Battery    *int   `json:"battery"`
	Charging   bool   `json:"charging"`
	Signal     *int   `json:"signal"`
	Network    string `json:"network"`
	SIMs       []SIM  `json:"sims"`
	AppVersion string `json:"app_version"`
}
