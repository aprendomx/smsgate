# Protocolo teléfono ⇄ servidor (v1)

Estado: aprobado e implementado en el servidor.

El teléfono siempre abre la conexión. El transporte normal es WebSocket; si falla
de forma persistente se usa long-polling HTTPS con los mismos mensajes.

## 1. Conexión

```
GET /v1/phone/ws
Authorization: Bearer <phone_token>
Sec-WebSocket-Protocol: smsgate.v1
```

- Cada trama es un mensaje de texto con un objeto JSON, de 64 KiB como máximo.
- Solo hay una conexión activa por teléfono. Una nueva reemplaza a la anterior.
- Al conectar, el servidor envía `config` y el teléfono envía `heartbeat`, sin
  esperarse entre sí. Después, cada lado envía lo que tenga pendiente.
- Ambos lados envían un ping de WebSocket cada 20 s. Sin pong en 20 s, la
  conexión se da por muerta.

### Cierre y reconexión

| Señal | Significado | Qué hace el teléfono |
|---|---|---|
| HTTP 401 | token inválido o revocado | avisa en la UI y reintenta cada 15 min |
| HTTP 429 | demasiados intentos fallidos desde la IP | respeta `Retry-After` |
| 4001 | reemplazada por otra conexión | reconecta con backoff |
| 4003 | token revocado | igual que 401 |
| 1009 | trama demasiado grande | registra el error y reconecta |
| otro | red, reinicio del servidor, etc. | reconecta con backoff |

Backoff: 1 s, 2 s, 4 s… hasta 60 s, con jitter de ±50 %. Vuelve a empezar tras
60 s de conexión estable o cuando cambia la red.

### Emparejamiento

El QR de `smsgate phone add` contiene:

```
smsgate://pair?url=https%3A%2F%2Fsms.example.com&token=sgp_...
```

El token es `sgp_` más 32 bytes aleatorios en base64url sin relleno. El servidor
solo guarda su SHA-256, así que el QR se muestra una única vez.

## 2. Reglas comunes

- **`type`**: tipo de mensaje. Los tipos y campos desconocidos se ignoran.
- **`seq`**: entero que empieza en 1 y crece con cada mensaje. Cada lado lleva su
  propia cuenta, que se reinicia en cada conexión.
- **`ref`**: en `ack` y `error`, el `seq` del mensaje al que se responde, dentro
  de la misma conexión.
- **Fechas**: RFC 3339 en UTC con milisegundos.

### Entrega al menos una vez

`send`, `status` e `inbound` se guardan en disco antes de enviarse y se reenvían
hasta recibir respuesta:

- a los `ack_timeout_sec` sin respuesta, en la misma conexión;
- en cada reconexión.

Un reenvío lleva un `seq` nuevo, y el `ack` de cualquiera de los intentos basta.
El receptor guarda **antes** de confirmar y deduplica por esta clave. Un duplicado
también se confirma.

| Mensaje | Clave |
|---|---|
| `send` | `id` |
| `status` | `id` + `status` |
| `inbound` | `id` |

`config` y `heartbeat` no se reenvían: el siguiente sustituye al anterior.

## 3. Servidor → teléfono

### `config`

```json
{"type":"config","seq":1,"heartbeat_sec":30,"rate_per_min":10,"ack_timeout_sec":15,"server_time":"2026-12-10T18:00:00.000Z"}
```

`rate_per_min` es informativo, porque el límite lo aplica el servidor. Con
`server_time` el teléfono corrige su reloj al evaluar `expires_at`.

### `send`

```json
{"type":"send","seq":2,"id":"01JERZ6Q8W3N5T7V9X1Y2Z3A4B","to":"+525512345678","content":"Servidor web-1 caído","sim":null,"expires_at":"2026-12-11T18:00:00.000Z"}
```

- `sim` es el subscription id. Con `null` se usa la SIM predeterminada para SMS o,
  si no hay, la primera activa.
- Si `expires_at` ya pasó y el envío no ha empezado, el teléfono no lo envía y
  reporta `failed` con error `expired`.

### `ack`

```json
{"type":"ack","seq":3,"ref":7}
```

Confirma un `status`, `inbound` o `heartbeat`.

### `error`

```json
{"type":"error","seq":4,"ref":8,"code":"invalid_message","message":"falta el campo id"}
```

Rechazo definitivo: el teléfono deja de reenviar ese mensaje y lo muestra en
Diagnóstico. Sin esto, un mensaje inválido se reenviaría para siempre.

Códigos: `invalid_message` y `unknown_message` (un `status` de un id que no existe
o que es de otro teléfono). Los fallos temporales del servidor no generan `error`;
simplemente no hay `ack`.

## 4. Teléfono → servidor

### `ack`

```json
{"type":"ack","seq":2,"ref":2}
```

El `send` ya está guardado en la cola local. No significa que el SMS haya salido.

### `status`

```json
{"type":"status","seq":3,"id":"01JERZ6Q8W3N5T7V9X1Y2Z3A4B","status":"sent","parts_sent":1,"parts_total":1,"at":"2026-12-10T18:00:03.120Z"}
```

```json
{"type":"status","seq":4,"id":"01JERZ6Q8W3N5T7V9X1Y2Z3A4B","status":"failed","error":"sms_no_service","parts_sent":1,"parts_total":3,"at":"2026-12-10T18:00:05.400Z"}
```

`sent` significa que salieron todas las partes, y `delivered`, que llegaron los
acuses de todas. Muchos operadores no devuelven acuses; en ese caso el mensaje se
queda en `sent`.

| `error` | Causa |
|---|---|
| `expired` | llegó al teléfono después de `expires_at` |
| `outcome_unknown` | no se pudo saber si el SMS salió, tras agotar los reenvíos o el plazo (sección 5) |
| `sim_unavailable` | la SIM pedida no está activa |
| `permission_denied` | falta el permiso `SEND_SMS` |
| `delivery_failed` | el operador informó que no pudo entregarlo |
| `sms_no_service`, `sms_radio_off`, `sms_limit_exceeded`, `sms_generic_failure` | resultados comunes de `SmsManager` |
| `sms_<n>` | cualquier otro código de `SmsManager` |

### `inbound`

```json
{"type":"inbound","seq":5,"id":"9b1f0c6e5d2a4837b6c1d0e9f8a7b6c5d4e3f2a1b0c9d8e7f6a5b4c3d2e1f0a9","from":"+525512345678","content":"OK","sim":1,"at":"2026-12-10T18:02:11.000Z"}
```

- Las partes se concatenan antes de enviarlo.
- `at` es la hora del centro de mensajes (SMSC), no la del teléfono.
- `id` es el SHA-256 en hexadecimal de los bytes UTF-8 de `from`, `at` en
  milisegundos Unix, `sim` y `content`, unidos con el byte `0x1F`.
- `from` va tal como lo entrega Android, porque puede ser un código corto o un
  nombre. El servidor lo normaliza.

Limitación: la hora del SMSC tiene resolución de segundos. Dos mensajes idénticos
del mismo número en el mismo segundo cuentan como uno.

### `heartbeat`

```json
{"type":"heartbeat","seq":1,"battery":87,"charging":true,"signal":3,"network":"wifi","sims":[{"id":1,"slot":0,"carrier":"Telcel","number":null}],"app_version":"1.0.0"}
```

Se envía al conectar y luego cada `heartbeat_sec`. `battery` va de 0 a 100,
`signal` de 0 a 4 o `null`, y `network` es `wifi`, `cellular` u `other`.

Tras 2 min sin heartbeat el teléfono pasa a `offline` y se emite `phone.offline`.
El siguiente heartbeat emite `phone.online`. Cuando el servidor arranca espera
2 min antes de declarar a alguien `offline`.

## 5. Estados de un mensaje saliente

```
queued ──► dispatched ──► sent ──► delivered
   │            │           │
   ▼            ▼           ▼
expired   failed/expired  failed
```

- **`dispatched`** se guarda antes de escribir en la conexión. Desde ese momento el
  teléfono podría tener el mensaje, así que el servidor ya no lo expira por su
  cuenta.
- **Orden**: `queued < dispatched < sent < delivered`. Solo se avanza, y se puede
  saltar pasos: un `delivered` que llega antes que `sent` se aplica directamente.
- **Finales**: `delivered`, `failed` y `expired` no cambian.
- Un evento tardío se confirma y se guarda en `message_events` con su fecha, pero
  no cambia el estado ni emite webhook.
- `failed` con error `expired` se guarda como `expired`.

### Expiración

`expires_at` es la fecha de creación más `SMSGATE_MESSAGE_TTL` (24 h por defecto).

- En `queued`: el servidor lo pasa a `expired` al vencer.
- En `dispatched`: se sigue reenviando hasta tener `ack`, y el teléfono decide. Si
  72 h después del primer despacho no hay resultado, pasa a `failed` con
  `outcome_unknown`.

### Proceso interrumpido durante un envío

El teléfono marca el mensaje como `sending` en Room justo antes de llamar a
`SmsManager`. Si al arrancar encuentra mensajes en `sending`:

1. Espera 5 min por los resultados, que Android puede entregar aunque el proceso
   se haya reiniciado.
2. Si no llegan, vuelve a enviar el SMS completo, siempre que no haya pasado
   `expires_at`. Lo hace 2 veces como máximo, para que un fallo repetido no genere
   envíos sin fin.
3. Si se agotan los reenvíos o el plazo, reporta `failed` con `outcome_unknown`.

El mensaje pasa a `sent` si cualquiera de los intentos se confirma. Cada intento
tiene sus propios PendingIntents, para no mezclar partes de uno y otro.

**Se prefiere un SMS duplicado a uno perdido.** El destinatario puede recibir el
mismo aviso hasta 3 veces en el peor caso.

Esto solo aplica si el proceso se interrumpió. Con el proceso vivo, un resultado que
tarda no provoca reenvío, porque el SMS puede seguir en la cola de Android. Si no hay
resultado al llegar `expires_at`, se reporta `failed` con `outcome_unknown`.

El teléfono conserva los ids recibidos al menos 7 días. Si recibe un `send` que ya
conoce, lo confirma y vuelve a enviar su último `status`.

### Revocación de un teléfono

El servidor cierra la conexión con 4003 en 1 s o menos. Sus mensajes en `queued`
pasan a `failed` con `phone_revoked`, y los que están en `dispatched`, a `failed`
con `outcome_unknown`.

## 6. Límite de envío

Por defecto, 10 SMS por minuto y teléfono, en una ventana deslizante de 60 s.

- Se cuentan **partes**, no mensajes: uno de 3 partes consume 3.
- Un mensaje con más partes que el límite espera a que la ventana esté vacía.
- Los reenvíos por falta de `ack` no consumen.
- Los reenvíos de un envío interrumpido los decide el teléfono y tampoco consumen.

## 7. Long-polling

El teléfono cambia a este modo tras 3 fallos seguidos del WebSocket con la red
disponible, y vuelve a probar el WebSocket cada 10 min.

```
POST /v1/phone/poll
Authorization: Bearer <phone_token>
```

```json
{"session":"5f0c2a9e7b3d4c18","wait_sec":25,"messages":[{"type":"heartbeat","seq":1,"battery":87,"charging":true,"signal":3,"network":"cellular","sims":[],"app_version":"1.0.0"}]}
```

```json
{"messages":[{"type":"config","seq":1,"heartbeat_sec":30,"rate_per_min":10,"ack_timeout_sec":15,"server_time":"2026-12-10T18:00:00.000Z"},{"type":"ack","seq":2,"ref":1}]}
```

- `session` es un valor aleatorio que elige el teléfono y equivale a una conexión:
  los `seq` viven dentro de ella y una nueva reemplaza a la anterior.
- El servidor responde en cuanto tiene mensajes o al cumplirse `wait_sec` (25 como
  máximo).
- Mientras una petición espera, el teléfono puede hacer otra con `wait_sec: 0`
  para entregar un `status` o un `inbound` sin demora.
- Una sesión reemplazada recibe HTTP 409 (`session_replaced`). Sin peticiones durante
  1 min, la sesión termina.
- `session` tiene de 8 a 64 caracteres y el body admite hasta 256 KiB.
- Una respuesta perdida no pierde mensajes: sin `ack`, se reenvían.
