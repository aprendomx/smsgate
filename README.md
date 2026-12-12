# smsgate

Gateway de SMS propio: un servidor en tu VPS y un Android que envía y recibe con su
SIM. Sin Firebase, sin nube ajena y sin Google Play.

```
cliente ──HTTPS──► Caddy ──► smsgate (VPS) ◄──WSS── app Android ⇄ red celular
                               └──► webhooks firmados
```

| | |
|---|---|
| [docs/deploy.md](docs/deploy.md) | instalar el servidor en un VPS |
| [docs/android.md](docs/android.md) | preparar el teléfono, permisos y firma |
| [docs/api.md](docs/api.md) | API HTTP, webhooks y compatibilidad con `smsd.py` |
| [docs/panel.md](docs/panel.md) | panel web: conversaciones, enviados, reenvío, alta de teléfonos con QR y API keys |
| [docs/protocol.md](docs/protocol.md) | protocolo entre teléfono y servidor |
| [examples/](examples/) | curl, Python, Go y verificación de webhooks |

## Primera prueba

Con el servidor ya [desplegado](docs/deploy.md) y el teléfono conectado por USB con la
depuración activa:

```bash
# 1. Compilar e instalar la app
make apk
adb install -r android/app/build/outputs/apk/debug/app-debug.apk

# 2. Subir el límite de SMS de Android
adb shell settings put global sms_outgoing_check_max_count 1000
adb shell settings put global sms_outgoing_check_interval_ms 60000

# 3. Dar de alta el teléfono y escanear el QR desde la app: en el VPS, o en el
#    panel (Teléfonos → Agregar teléfono) con una llave admin
smsgate phone add "android-oficina"

# 4. Enviar, y contestar desde el otro teléfono
smsgate send 5512345678 "Hola desde smsgate" --wait 60s
smsgate inbox
```

Con varios teléfonos, cada API key puede limitarse a los suyos: solo envía por ellos y
solo ve sus mensajes ([docs/api.md](docs/api.md)).

La app te lleva a Diagnóstico para conceder los permisos y quitar la restricción de
batería.

### Sin VPS, por USB

```bash
make build
server/bin/smsgate phone add prueba --url http://127.0.0.1:8080
server/bin/smsgate serve
adb reverse tcp:8080 tcp:8080      # en otra terminal
```

### Sin teléfono

`server/bin/fakephone -token sgp_...` simula uno, con acks perdidos (`-drop-acks`),
estados desordenados (`-reorder`) y cortes (`-disconnect-every 10s`).

## Desarrollo

Requiere Go 1.26, JDK 17 o posterior y el SDK de Android 36.

```bash
make test      # Go (incluye punta a punta) y Android
make lint
make release   # linux/amd64, linux/arm64 y darwin/arm64
```

## Licencia

[MIT](LICENSE).
