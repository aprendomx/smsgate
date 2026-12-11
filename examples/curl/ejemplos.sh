#!/bin/sh
# Uso: SMSGATE_URL=https://sms.example.com SMSGATE_KEY=sgk_... ./ejemplos.sh 5512345678
set -eu
auth="Authorization: Bearer $SMSGATE_KEY"

# Enviar. Con el mismo request_id, repetir la petición no duplica el SMS.
curl -fsS -H "$auth" -d "{\"to\":\"$1\",\"content\":\"Prueba\",\"request_id\":\"prueba-$(date +%F)\"}" \
	"$SMSGATE_URL/v1/messages"

# Consultar
curl -fsS -H "$auth" "$SMSGATE_URL/v1/messages?limit=5"
curl -fsS -H "$auth" "$SMSGATE_URL/v1/inbound?limit=5"
curl -fsS -H "$auth" "$SMSGATE_URL/v1/conversations/$1"
curl -fsS -H "$auth" "$SMSGATE_URL/v1/phones"
