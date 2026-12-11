package panel

import (
	"strings"

	"github.com/aprendomx/smsgate/server/internal/core"
)

var statuses = []core.Status{core.Queued, core.Dispatched, core.Sent, core.Delivered, core.Failed, core.Expired}

var statusNames = map[core.Status]string{
	core.Queued: "En cola", core.Dispatched: "En el teléfono", core.Sent: "Enviado",
	core.Delivered: "Entregado", core.Failed: "Falló", core.Expired: "Caducó",
}

var reasons = map[string]string{
	"outcome_unknown":     "No se sabe si salió: es posible que haya llegado",
	"sim_unavailable":     "La SIM pedida no está activa",
	"permission_denied":   "La app no tiene permiso para enviar SMS",
	"delivery_failed":     "El operador no pudo entregarlo",
	"opted_out":           "El número pidió la baja",
	"phone_revoked":       "El teléfono se revocó antes de enviarlo",
	"sms_no_service":      "El teléfono no tenía señal",
	"sms_radio_off":       "El teléfono tenía la red móvil apagada",
	"sms_limit_exceeded":  "Android bloqueó el envío por su límite de SMS",
	"sms_generic_failure": "El envío falló en el teléfono o en el operador",
}

// reason explica un código de error, o lo devuelve tal cual si no se conoce.
func reason(code *string) string {
	if code == nil {
		return ""
	}
	if s := reasons[*code]; s != "" {
		return s
	}
	return *code
}

// short recorta un texto a una línea para las listas.
func short(s string) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > 90 {
		return string(r[:89]) + "…"
	}
	return string(r)
}
