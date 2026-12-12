# API HTTP (v1)

Estado: aprobado e implementado.

## Generalidades

- Autenticación: `Authorization: Bearer <api_key>`. La llave es `sgk_` más 32 bytes
  aleatorios en base64url.
- Permisos: `send` para enviar, `read` para consultar. `admin` incluye ambos
  y da acceso al [panel web](panel.md); ningún endpoint de la API lo exige.
- Una llave puede limitarse a uno o varios teléfonos (`apikey add --phones` o el
  panel). Entonces solo envía por ellos y solo ve sus mensajes, recibidos,
  conversaciones y teléfonos; lo demás responde `404`. Sin teléfonos ve **todos** los
  mensajes, no solo los que creó. Una llave `admin` no se puede limitar.
- Body de 64 KiB como máximo. Fechas en RFC 3339 UTC.

### Errores

```json
{"error":{"code":"invalid_request","message":"content no puede estar vacío"}}
```

| HTTP | `code` |
|---|---|
| 400 | `invalid_request` |
| 401 | `unauthorized` |
| 403 | `forbidden` (falta un permiso) |
| 404 | `not_found` |
| 409 | `request_id_conflict`, `no_phone` |
| 413 | `body_too_large` |
| 422 | `invalid_number`, `opted_out` |
| 429 | `too_many_attempts` (10 autenticaciones fallidas en 5 min desde una IP) |
| 500 | `internal` (se registra en el log del servidor) |

### Paginación

Las listas van de la más reciente a la más antigua. `limit` es 50 por defecto y 200
como máximo. Si `next_cursor` no es `null`, se pasa como `cursor` para continuar.

### Números

Se quitan espacios, guiones, puntos y paréntesis. Después:

| Entrada | Resultado |
|---|---|
| `5512345678` | `+525512345678` |
| `525512345678` | `+525512345678` |
| `+5215512345678` (formato móvil antiguo) | `+525512345678` |
| `0445512345678`, `0455512345678` | `+525512345678` |
| `0014155550123` | `+14155550123` |
| `+14155550123` | igual |

Cualquier otra forma es `invalid_number`, incluidos los códigos cortos. En los
mensajes **entrantes**, un remitente que no se puede normalizar se guarda tal cual.

## Mensajes salientes

### `POST /v1/messages`

Permiso: `send`.

```json
{"to":["5512345678","+525587654321"],"content":"Mantenimiento hoy a las 22:00","request_id":"mant-2026-12-10"}
```

| Campo | |
|---|---|
| `to` | string o lista de hasta 100; los repetidos se ignoran |
| `content` | de 1 a 10 partes (hasta 1530 caracteres GSM-7 o 670 con emojis o ciertos acentos) |
| `phone_id` | opcional si hay un solo teléfono activo (o la llave se limita a uno); obligatorio si hay varios. Uno fuera de los de la llave da `403` |
| `sim` | opcional, subscription id |
| `request_id` | opcional, hasta 128 caracteres |

Respuesta `202`:

```json
{
  "messages": [
    {"id":"01JERZ6Q8W3N5T7V9X1Y2Z3A4B","to":"+525512345678","status":"queued","parts":1,"duplicate":false}
  ],
  "rejected": [
    {"to":"+525587654321","code":"opted_out"}
  ]
}
```

- **Rechazos por destinatario**: un número inválido o dado de baja no detiene a los
  demás. Si se rechazan todos, la respuesta es `422` con el `code` del primero y la
  misma lista `rejected`.
- **Idempotencia**: `request_id` es único por llave y destinatario. Al repetirlo se
  devuelve el mensaje existente con `duplicate: true` y su estado actual. Si cambia
  `content`, `phone_id` o `sim`, responde `409 request_id_conflict` y no crea nada.
- **`no_phone`**: no hay teléfonos dados de alta. Un teléfono desconectado no es un
  error: el mensaje espera en `queued` hasta expirar.

### `GET /v1/messages/{id}`

Permiso: `read`.

```json
{
  "id":"01JERZ6Q8W3N5T7V9X1Y2Z3A4B",
  "request_id":"mant-2026-12-10",
  "phone_id":"01JERY0000000000000000PH0N",
  "sim":null,
  "to":"+525512345678",
  "content":"Mantenimiento hoy a las 22:00",
  "status":"delivered",
  "error":null,
  "attempts":1,
  "parts":1,
  "created_at":"2026-12-10T18:00:00.000Z",
  "expires_at":"2026-12-11T18:00:00.000Z",
  "dispatched_at":"2026-12-10T18:00:00.050Z",
  "sent_at":"2026-12-10T18:00:03.120Z",
  "delivered_at":"2026-12-10T18:00:06.900Z",
  "failed_at":null,
  "expired_at":null
}
```

Los estados y los valores de `error` están en [protocol.md](protocol.md).
`attempts` cuenta las entregas al teléfono, no los SMS enviados.

### `GET /v1/messages`

Permiso: `read`. Filtros: `status`, `phone_id`, `to`, `since`, `limit`, `cursor`.

```json
{"messages":[],"next_cursor":null}
```

## Mensajes entrantes

### `GET /v1/inbound` y `GET /v1/inbound/{id}`

Permiso: `read`. Filtros de la lista: `from`, `since`, `limit`, `cursor`.

```json
{
  "inbound": [
    {
      "id":"9b1f0c6e5d2a4837b6c1d0e9f8a7b6c5d4e3f2a1b0c9d8e7f6a5b4c3d2e1f0a9",
      "phone_id":"01JERY0000000000000000PH0N",
      "sim":1,
      "from":"+525512345678",
      "content":"OK",
      "received_at":"2026-12-10T18:02:11.000Z",
      "in_reply_to":"01JERZ6Q8W3N5T7V9X1Y2Z3A4B",
      "opt_out":false
    }
  ],
  "next_cursor": null
}
```

`in_reply_to` es el último saliente a ese número en las 72 h previas que haya
llegado al menos a `dispatched` y no sea `failed` ni `expired`; si no hay, `null`.
Es una aproximación: un SMS no indica a qué mensaje responde.

### Bajas

Si el mensaje **completo** es una palabra de `SMSGATE_OPTOUT_KEYWORDS` (por defecto
`STOP,BAJA,ALTO`), el número queda dado de baja. No importan mayúsculas, acentos,
espacios ni puntuación final: "¿Cuándo es la baja?" no cuenta, "Baja." sí.

- El mensaje se guarda y se notifica con `opt_out: true`.
- Los mensajes de ese número que sigan en `queued` pasan a `failed` con `opted_out`.
- Se revierte con `smsgate optout remove <número>`.
- Con la variable vacía se desactiva todo, incluido el rechazo de envíos.

## Conversaciones

### `GET /v1/conversations/{number}`

Permiso: `read`. Acepta 10 dígitos o E.164 (`+` codificado como `%2B`).

Devuelve los últimos `limit` mensajes en orden cronológico; `cursor` trae los
anteriores.

```json
{
  "number":"+525512345678",
  "opted_out":false,
  "items":[
    {"direction":"outbound","id":"01JERZ6Q8W3N5T7V9X1Y2Z3A4B","content":"Mantenimiento hoy a las 22:00","status":"delivered","at":"2026-12-10T18:00:00.000Z"},
    {"direction":"inbound","id":"9b1f0c6e5d2a4837b6c1d0e9f8a7b6c5d4e3f2a1b0c9d8e7f6a5b4c3d2e1f0a9","content":"OK","at":"2026-12-10T18:02:11.000Z"}
  ],
  "next_cursor":null
}
```

## Teléfonos

### `GET /v1/phones`

Permiso: `read`.

```json
{
  "phones":[
    {
      "id":"01JERY0000000000000000PH0N",
      "name":"android-oficina",
      "number":"+525500000000",
      "online":true,
      "last_seen":"2026-12-10T18:05:00.000Z",
      "app_version":"1.0.0",
      "battery":87,
      "charging":true,
      "signal":3,
      "network":"wifi",
      "sims":[{"id":1,"slot":0,"carrier":"Telcel","number":null}]
    }
  ]
}
```

## Salud

### `GET /health`

Sin autenticación.

```json
{"ok":true,"phones_online":1}
```

## Webhooks

Se administran con el CLI. El servidor hace `POST` a la URL con:

```
Content-Type: application/json
X-Smsgate-Timestamp: 1765389731
X-Smsgate-Signature: sha256=<hex>
```

```json
{
  "id":"01JERZ9ZZZ0000000000000EVT",
  "type":"message.received",
  "created_at":"2026-12-10T18:02:12.000Z",
  "data":{
    "id":"9b1f0c6e5d2a4837b6c1d0e9f8a7b6c5d4e3f2a1b0c9d8e7f6a5b4c3d2e1f0a9",
    "phone_id":"01JERY0000000000000000PH0N",
    "sim":1,
    "from":"+525512345678",
    "content":"OK",
    "received_at":"2026-12-10T18:02:11.000Z",
    "in_reply_to":"01JERZ6Q8W3N5T7V9X1Y2Z3A4B",
    "opt_out":false
  }
}
```

| Evento | `data` |
|---|---|
| `message.sent`, `.delivered`, `.failed`, `.expired` | el mensaje, **sin `content`** |
| `message.received` | el entrante; con `--no-content` se omite `content` |
| `phone.online`, `phone.offline` | `id`, `name`, `last_seen`, `battery`, `charging` |

### Firma

`hex(hmac_sha256(secreto, timestamp + "." + body))`, sobre los bytes exactos del
body. El receptor debe comparar en tiempo constante y rechazar diferencias de reloj
mayores a 5 min. La hora y la firma se recalculan en cada intento.

Vector de prueba:

```
secreto:   whsec_prueba
timestamp: 1765389731
body:      {"id":"evt_1","type":"message.received"}
firma:     sha256=2dccc0465d8065117a2e2df55e8b29ec4b3f4300bf7948cbe18edff65dce941f
```

### Entrega

- Éxito: cualquier 2xx en menos de 5 s.
- Se reintenta ante 5xx, 408, 429, timeout o error de red. Hasta 8 intentos, con
  esperas de 1 min, 5 min, 15 min, 1 h, 3 h, 7 h y 12 h (unas 23 h en total).
- Cualquier otro 4xx o una redirección es un fallo definitivo.
- Puede haber duplicados y desorden. Deduplica por `id`.
- Las entregas terminadas se borran a los 30 días.
- `smsgate webhook test <id>` envía un evento `webhook.test` firmado, sin reintentos.

### Destinos permitidos

Solo `https://` hacia direcciones públicas. Se rechazan loopback, redes privadas,
CGNAT, link-local y multicast, en IPv4 e IPv6. Se valida al dar de alta y otra vez
la IP real de cada conexión, para que un cambio de DNS no lo evite.
`SMSGATE_WEBHOOK_ALLOW_PRIVATE=1` permite destinos privados y `http://`.

## Compatibilidad con el prototipo

`POST /send` y `GET /jobs/{id}` conservan la forma de `reference/smsd.py`. Para
mover un script basta con cambiar la URL y usar como token una API key con los
permisos `send,read`. El propio `smsd.py send` funciona con `SMSD_URL` y
`SMSD_TOKEN`.

### `POST /send`

```json
{"to":["5512345678","+525587654321"],"message":"Servidor web-1 caído"}
```

Respuesta `202`:

```json
{"jobs":[{"id":"01JERZ6Q8W3N5T7V9X1Y2Z3A4B","to":"+525512345678"},{"id":"01JERZ6Q8W3N5T7V9X1Y2Z3A4C","to":"+525587654321"}]}
```

- Si un número es inválido, responde `400` y no envía a ninguno, igual que el prototipo.
- Los números dados de baja se omiten de `jobs` y aparecen en un campo adicional,
  `rejected`. Si todos lo están, responde `400`.
- Los errores son un string: `{"error":"faltan 'to' y/o 'message'"}`.

### `GET /jobs/{id}`

```json
{
  "id":"01JERZ6Q8W3N5T7V9X1Y2Z3A4B",
  "to":"+525512345678",
  "message":"Servidor web-1 caído",
  "status":"delivered",
  "attempts":1,
  "created":"2026-12-10T12:00:00",
  "submitted":"2026-12-10T12:00:00",
  "sent":"2026-12-10T18:00:03.120Z",
  "delivered":"2026-12-10T18:00:06.900Z"
}
```

- `status` es `queued`, `submitted` (nuestro `dispatched`), `sent`, `delivered`,
  `failed` o `expired`. Ya no aparecen `sending` ni `retrying`.
- Cada fecha y `error` solo aparecen cuando existen. `created` y `submitted` van en
  la hora local del servidor, sin zona, como en el prototipo.

### Diferencias con el prototipo

| | Prototipo | smsgate |
|---|---|---|
| Token | opcional | obligatorio |
| Id | 12 caracteres hexadecimales | ULID de 26 caracteres |
| `provider_id`, `provider_status` | presentes | no existen |
| Destinatarios por petición | sin límite | 100 |
| Largo del mensaje | sin límite | 10 partes |
| Número repetido en la lista | dos SMS | un SMS; el job se repite en la respuesta |
| `GET /health` | `backend`, `ready`, `queued`, `status`, `error` | `ok`, `phones_online` |
| `POST /webhooks/httpsms` | presente | no existe |

Con varios teléfonos activos `/send` responde `400`, porque no permite elegir uno,
salvo que la llave se limite a un solo teléfono.
