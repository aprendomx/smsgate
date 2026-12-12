# Panel web

Lo sirve el mismo binario en `/panel/`, sin nada más que instalar. Incluye htmx 2.0.11
(licencia 0BSD) y no carga recursos de otros sitios.

```bash
smsgate apikey add "panel" --perm admin
```

Abre `https://tu-dominio/panel/` y entra con esa llave. Sin una llave `admin` activa
nadie puede entrar.

| Sección | |
|---|---|
| Conversaciones | enviados y recibidos, agrupados por número |
| Enviados | filtro por estado y número; historial de cada mensaje |
| Teléfonos | conexión, batería, señal, SIM y versión de la app; alta con QR, nuevo QR y revocar |
| API keys | crear, cambiar permisos y teléfonos, revocar |

Las páginas se actualizan cada 10 s y muestran las horas en la zona de tu navegador.

## Teléfonos

**Agregar teléfono** da de alta uno y muestra su QR para escanearlo con la app. El QR
lleva la URL de `SMSGATE_PUBLIC_URL` (o la del navegador, si no está definida) y el
token, y se muestra una sola vez: recargar la página no lo vuelve a mostrar.

**Nuevo QR** cambia el token de un teléfono existente: el teléfono se desconecta en ese
momento y hay que escanear el QR nuevo. Conserva su id, sus mensajes y las API keys
asociadas. Sirve si se perdió el QR o se cambió de aparato.

**Revocar** desconecta el teléfono y falla sus mensajes pendientes. No se puede deshacer.

## API keys

Una llave nueva se muestra una sola vez, al crearla. Cada llave tiene permisos (Enviar,
Leer, Admin) y, opcionalmente, teléfonos: con teléfonos marcados solo envía por ellos y
solo ve sus mensajes, así cada sistema o cliente ve lo suyo. Sin teléfonos usa todos.
Una llave Admin siempre usa todos.

La llave con la que entraste no se puede revocar ni perder Admin desde el panel. Si
otra sesión le quita Admin o la revoca, esa sesión termina en la siguiente página.

## Reenvío

Los mensajes que fallaron o caducaron tienen un botón **Reenviar**, que crea un mensaje
nuevo con el mismo texto. Cada mensaje se reenvía una sola vez: repetir la acción lleva
al reenvío que ya existe. Si ese también falla, se puede reenviar a su vez.

Si el error es «No se sabe si salió», el SMS pudo haber llegado y el reenvío lo
duplicaría.

Se usa el mismo teléfono y la misma SIM. Si el teléfono se revocó, sale por el único
activo, con su SIM predeterminada.

## Seguridad

- La sesión dura 12 h, en una cookie `HttpOnly`, `SameSite=Strict` y `Secure` (salvo en
  `localhost`). Se guarda en memoria: reiniciar el servidor cierra todas.
- `smsgate apikey revoke <id>` cierra de inmediato las sesiones de esa llave.
- Cuenta para el mismo límite de intentos fallidos por IP que la API.
- Quien entra ve el texto de todos los SMS y puede reenviar. Las altas y
  revocaciones siguen siendo solo por CLI.

Para no exponerlo a internet, limita `/panel/` a tu IP o VPN en el Caddyfile, dentro del
bloque del sitio:

```
@ajeno {
	path /panel /panel/*
	not remote_ip 203.0.113.7
}
respond @ajeno 403
```
