# Despliegue en un VPS

Para Ubuntu 24.04+ o Debian 13 recién creados. Sustituye `sms.example.com` y `VPS`.

## 1. DNS

Crea un registro A (y AAAA, si usas IPv6) de `sms.example.com` hacia el VPS. Caddy lo
necesita para obtener el certificado.

## 2. Paquetes y firewall

```bash
sudo apt update && sudo apt full-upgrade -y
sudo apt install -y caddy sqlite3 ufw unattended-upgrades

sudo ufw default deny incoming
sudo ufw default allow outgoing
sudo ufw allow 22/tcp
sudo ufw allow 80/tcp
sudo ufw allow 443/tcp
sudo ufw enable
```

Si tu SSH no usa el puerto 22, permite el tuyo **antes** de `ufw enable`. Conviene
entrar solo con llave: `PasswordAuthentication no` en `/etc/ssh/sshd_config.d/`.

## 3. Instalar

En tu computadora:

```bash
make package ARCH=amd64          # o arm64
scp server/bin/smsgate-amd64.tar.gz VPS:
```

En el VPS:

```bash
tar xzf smsgate-amd64.tar.gz && cd smsgate
sudo ./install.sh
sudo nano /etc/smsgate/smsgate.env         # SMSGATE_PUBLIC_URL
sudo nano Caddyfile                        # tu dominio
sudo cp Caddyfile /etc/caddy/Caddyfile

sudo systemctl enable --now smsgate smsgate-backup.timer
sudo systemctl restart caddy
curl https://sms.example.com/health        # {"ok":true,"phones_online":0}
```

`install.sh` crea el usuario `smsgate`, sin privilegios ni shell. El comando `smsgate`
es un envoltorio que ejecuta el CLI con ese usuario y su configuración.

## 4. Altas

```bash
smsgate apikey add "panel" --perm admin    # para entrar a https://tu-dominio/panel/
smsgate phone add "android-oficina"        # escanea el QR con la app
smsgate apikey add "monitoreo" --perm send,read   # --phones <id> la limita a un teléfono
smsgate webhook add https://... --events phone.offline,phone.online,message.received
smsgate send 5512345678 "Prueba" --wait 60s
```

Con la llave `panel`, las altas de teléfonos y de API keys también se hacen desde el
[panel web](panel.md): el QR se muestra en el navegador y las llaves se limitan a
teléfonos con casillas.

## 5. Respaldos

Cada día a las 3:30 se guarda una copia verificada en `/var/lib/smsgate/backups`, con
14 días de historial. Está en el mismo disco, así que cópiala también a otro equipo
tuyo:

```bash
rsync -a --rsync-path="sudo rsync" VPS:/var/lib/smsgate/backups/ ~/respaldos/smsgate/
```

**Contienen el texto de los SMS y los secretos de los webhooks.** Guárdalos cifrados.
Los tokens y API keys no están en claro: solo su hash.

Para restaurar:

```bash
sudo systemctl stop smsgate
sudo sh -c 'gzip -dc /var/lib/smsgate/backups/smsgate-FECHA.db.gz > /var/lib/smsgate/smsgate.db'
sudo rm -f /var/lib/smsgate/smsgate.db-wal /var/lib/smsgate/smsgate.db-shm
sudo chown smsgate:smsgate /var/lib/smsgate/smsgate.db
sudo systemctl start smsgate
```

Los mensajes que seguían en cola al hacer el respaldo se enviarán si no han expirado.
El teléfono ignora los que ya recibió.

## 6. Actualizar

Repite el paso 3 hasta `install.sh`, que conserva tu configuración, y ejecuta
`sudo systemctl restart smsgate`. Las migraciones se aplican al arrancar. Haz antes un
respaldo con `sudo systemctl start smsgate-backup`.

## Operación

```bash
journalctl -u smsgate -f
systemctl list-timers smsgate-backup
```

Los logs no incluyen el texto de los SMS y solo muestran los 4 últimos dígitos de los
números.

| Variable | Defecto | |
|---|---|---|
| `SMSGATE_DB` | `smsgate.db` | ruta de la base |
| `SMSGATE_LISTEN` | `127.0.0.1:8080` | no lo expongas sin TLS |
| `SMSGATE_PUBLIC_URL` | | URL que va en el QR |
| `SMSGATE_RATE_PER_MIN` | `10` | partes por minuto y teléfono |
| `SMSGATE_MESSAGE_TTL` | `24h` | vigencia de un mensaje sin despachar |
| `SMSGATE_OPTOUT_KEYWORDS` | `STOP,BAJA,ALTO` | vacío desactiva las bajas |
| `SMSGATE_WEBHOOK_ALLOW_PRIVATE` | `0` | permite webhooks a redes privadas y `http://` |
| `SMSGATE_TRUSTED_PROXIES` | `127.0.0.0/8,::1/128` | de quién se acepta `X-Forwarded-For` |
| `SMSGATE_LOG_LEVEL` | `info` | |

## Con un nginx que ya ocupa los puertos 80 y 443

Si el servidor ya tiene nginx (por ejemplo, con WordOps), no instales Caddy: smsgate
se publica como un sitio más. En `deploy/nginx/` hay un ejemplo:

- `00-smsgate.conf` va en `/etc/nginx/conf.d/` (debe cargarse antes que el sitio). Define un log que oculta los números
  de teléfono de las URLs y quita las query strings, con el formato `rt_cache` de
  WordOps para que fail2ban lo siga leyendo.
- `sms.example.com.conf` es el sitio: proxy a `127.0.0.1:8080`, WebSocket, timeouts de
  120 s (mayores que el long-polling) y body de 300 KB.

Saca el certificado antes de activar el sitio, con el método que ya use el servidor
(certbot o acme.sh con webroot `/var/www/html`), y luego `nginx -t && systemctl reload nginx`.

## Docker (opcional)

```bash
docker build -t smsgate .
docker run -d --name smsgate --restart unless-stopped -p 127.0.0.1:8080:8080 \
  -v smsgate:/data -e SMSGATE_PUBLIC_URL=https://sms.example.com \
  -e SMSGATE_TRUSTED_PROXIES=127.0.0.0/8,172.16.0.0/12 smsgate
docker exec smsgate /smsgate phone list
```

Dentro del contenedor, Caddy aparece con una IP de la red de Docker. Sin
`SMSGATE_TRUSTED_PROXIES`, todos los clientes compartirían el límite de intentos
fallidos.
