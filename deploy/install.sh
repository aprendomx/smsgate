#!/bin/sh
# Instala o actualiza smsgate en Ubuntu/Debian. Ejecútalo como root, con el
# binario "smsgate" en esta misma carpeta. No sobrescribe la configuración.
set -eu
[ "$(id -u)" = 0 ] || { echo "Ejecútalo con sudo" >&2; exit 1; }
cd "$(dirname "$0")"
[ -f smsgate ] || { echo "Falta el binario smsgate en $(pwd)" >&2; exit 1; }

id smsgate >/dev/null 2>&1 ||
	useradd --system --user-group --home-dir /var/lib/smsgate --shell /usr/sbin/nologin smsgate
install -d -m 0755 /usr/local/lib/smsgate
install -d -m 0750 -o root -g smsgate /etc/smsgate
install -d -m 0700 -o smsgate -g smsgate /var/lib/smsgate
install -m 0755 smsgate smsgate-backup /usr/local/lib/smsgate/
install -m 0755 smsgate-cli /usr/local/bin/smsgate
[ -f /etc/smsgate/smsgate.env ] ||
	install -m 0640 -o root -g smsgate smsgate.env /etc/smsgate/smsgate.env
install -m 0644 smsgate.service smsgate-backup.service smsgate-backup.timer /etc/systemd/system/
systemctl daemon-reload
echo "Listo. Revisa /etc/smsgate/smsgate.env y reinicia con: systemctl restart smsgate"
