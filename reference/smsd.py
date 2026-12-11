#!/usr/bin/env python3
"""
smsd — servicio local de avisos por SMS.

Backends intercambiables, mismo API local:
  httpsms  → un Android con la app httpSMS (nube httpsms.com o servidor propio)
  sim800l  → módem SIM800L/A7670/SIM7600 por serial

Modos:
  smsd.py serve                      levanta el servicio HTTP (cola + reintentos)
  smsd.py status                     estado del backend
  smsd.py test +5255XXXXXXXX "hola"  envía un SMS directo, sin servicio
  smsd.py send +5255XXXXXXXX "hola"  encola un SMS en el servicio que ya corre

Variables de entorno:
  SMSD_BACKEND  httpsms | sim800l                      (default httpsms)
  SMSD_HOST     default 127.0.0.1
  SMSD_HTTP     default 8025
  SMSD_TOKEN    si se define, el API exige "Authorization: Bearer <token>"
  SMSD_URL      para el subcomando send, default http://127.0.0.1:8025

  httpsms:
  HTTPSMS_API_KEY      API key de https://httpsms.com/settings      (obligatoria)
  HTTPSMS_FROM         número del Android que envía, +52...         (obligatorio)
  HTTPSMS_URL          default https://api.httpsms.com (cámbialo si lo alojas tú)
  HTTPSMS_WEBHOOK_KEY  signing key del webhook; activa POST /webhooks/httpsms

  sim800l (requiere pip3 install pyserial):
  SMSD_PORT   puerto serial, p. ej. /dev/cu.usbserial-110
  SMSD_BAUD   default 9600
"""
import argparse
import base64
import collections
import hashlib
import hmac
import json
import logging
import os
import queue
import re
import sys
import threading
import time
import urllib.error
import urllib.request
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

try:
    import serial
except ImportError:
    serial = None

log = logging.getLogger("smsd")

RE_OK = re.compile(r"\r\nOK\r\n")
RE_ERR = re.compile(r"(\+CM[ES] )?ERROR(:[^\r\n]*)?\r\n")
RE_PROMPT = re.compile(r">\s?")

# Caracteres que viajan seguros en modo texto con CSCS="IRA" (160 por SMS).
# Todo lo demás (acentos, ñ, emoji, [] {} ~ € ...) se manda en UCS2 (70 por SMS).
SAFE_ASCII = set(
    "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
    " \n\r!\"#%&'()*+,-./:;<=>?@$_"
)


class ModemError(Exception):
    pass


def normalize_number(n: str) -> str:
    n = re.sub(r"[^\d+]", "", n or "")
    if re.fullmatch(r"\d{10}", n):          # número mexicano a 10 dígitos
        n = "+52" + n
    elif re.fullmatch(r"52\d{10}", n):
        n = "+" + n
    if not re.fullmatch(r"\+\d{8,15}", n):
        raise ValueError(f"número inválido: {n!r}")
    return n


def split_message(text: str):
    """Devuelve (encoding, [partes]). Partes sueltas con prefijo (i/n) si no cabe en una."""
    if set(text) <= SAFE_ASCII:
        enc, limit = "ascii", 160
        units = lambda s: len(s)
    else:
        enc, limit = "ucs2", 70
        units = lambda s: len(s.encode("utf-16-be")) // 2
    if units(text) <= limit:
        return enc, [text]
    body = limit - 7  # espacio para "(9/9) "
    parts, cur = [], ""
    for ch in text:
        if units(cur + ch) > body:
            parts.append(cur)
            cur = ""
        cur += ch
    if cur:
        parts.append(cur)
    n = len(parts)
    return enc, [f"({i}/{n}) {p}" for i, p in enumerate(parts, 1)]


class Modem:
    def __init__(self, port: str, baud: int = 9600):
        self.port, self.baud = port, baud
        self.ser = None
        self.lock = threading.RLock()
        self.charset = None

    # --- bajo nivel -------------------------------------------------------
    def open(self):
        if serial is None:
            raise ModemError("falta pyserial:  pip3 install pyserial")
        self.close()
        self.ser = serial.Serial(self.port, self.baud, timeout=0.2)
        time.sleep(0.3)
        self.ser.reset_input_buffer()
        self.charset = None

    def close(self):
        if self.ser:
            try:
                self.ser.close()
            except Exception:
                pass
        self.ser = None

    def _read_until(self, patterns, timeout):
        buf = b""
        end = time.monotonic() + timeout
        while time.monotonic() < end:
            chunk = self.ser.read(self.ser.in_waiting or 1)
            if chunk:
                buf += chunk
                text = buf.decode("latin-1")
                for p in patterns:
                    if p.search(text):
                        return text
        raise TimeoutError(f"sin respuesta del módem: {buf.decode('latin-1')!r}")

    def cmd(self, command: str, timeout: float = 5) -> str:
        self.ser.reset_input_buffer()
        self.ser.write((command + "\r").encode())
        resp = self._read_until([RE_OK, RE_ERR], timeout)
        if RE_ERR.search(resp):
            raise ModemError(f"{command} -> {resp.strip()}")
        return resp

    # --- alto nivel -------------------------------------------------------
    def init(self, reg_timeout: float = 90):
        with self.lock:
            self.open()
            for _ in range(10):
                try:
                    self.cmd("AT", 2)
                    break
                except (TimeoutError, ModemError):
                    time.sleep(1)
            else:
                raise ModemError("el módem no responde a AT (revisa TX/RX, GND y alimentación)")
            self.cmd("ATE0")
            self.cmd("AT+CMEE=2")
            pin = self.cmd("AT+CPIN?")
            if "READY" not in pin:
                raise ModemError(f"SIM no lista: {pin.strip()}")
            self.cmd("AT+CMGF=1")
            end = time.monotonic() + reg_timeout
            while True:
                reg = self.cmd("AT+CREG?")
                m = re.search(r"\+CREG:\s*\d,(\d)", reg)
                if m and m.group(1) in ("1", "5"):
                    break
                if time.monotonic() > end:
                    raise ModemError(f"no se registró en la red (¿hay 2G aquí?): {reg.strip()}")
                time.sleep(2)
            log.info("módem listo: %s", self.status())

    def status(self) -> dict:
        with self.lock:
            csq = self.cmd("AT+CSQ")
            reg = self.cmd("AT+CREG?")
            cops = self.cmd("AT+COPS?")
        m = re.search(r"\+CSQ:\s*(\d+)", csq)
        rssi = int(m.group(1)) if m else None
        r = re.search(r"\+CREG:\s*\d,(\d)", reg)
        o = re.search(r'\+COPS:[^"]*"([^"]*)"', cops)
        return {
            "rssi": rssi,                                    # 0-31, 99 = sin dato
            "dbm": (-113 + 2 * rssi) if rssi not in (None, 99) else None,
            "registered": bool(r and r.group(1) in ("1", "5")),
            "roaming": bool(r and r.group(1) == "5"),
            "operator": o.group(1) if o else None,
        }

    def _set_charset(self, enc: str):
        if self.charset == enc:
            return
        if enc == "ascii":
            self.cmd('AT+CSCS="IRA"')
            self.cmd("AT+CSMP=17,167,0,0")
        else:
            self.cmd('AT+CSCS="UCS2"')
            self.cmd("AT+CSMP=17,167,0,8")
        self.charset = enc

    def send_sms(self, number: str, text: str) -> list:
        number = normalize_number(number)
        enc, parts = split_message(text)
        refs = []
        with self.lock:
            self._set_charset(enc)
            for part in parts:
                if enc == "ascii":
                    dest, payload = number, part
                else:
                    dest = number.encode("utf-16-be").hex().upper()
                    payload = part.encode("utf-16-be").hex().upper()
                self.ser.reset_input_buffer()
                self.ser.write(f'AT+CMGS="{dest}"\r'.encode())
                resp = self._read_until([RE_PROMPT, RE_ERR], 10)
                if RE_ERR.search(resp):
                    raise ModemError(f"CMGS rechazado: {resp.strip()}")
                self.ser.write(payload.encode() + b"\x1a")
                try:
                    resp = self._read_until([RE_OK, RE_ERR], 60)
                except TimeoutError:
                    self.ser.write(b"\x1b")  # aborta el mensaje a medias
                    raise
                if RE_ERR.search(resp):
                    raise ModemError(f"envío falló: {resp.strip()}")
                m = re.search(r"\+CMGS:\s*(\d+)", resp)
                refs.append(int(m.group(1)) if m else None)
                if len(parts) > 1:
                    time.sleep(2)
        return refs


class TransientError(Exception):
    """Error que vale la pena reintentar (red, 5xx, módem caído)."""


class PermanentError(Exception):
    """Error que no se arregla reintentando (número inválido, 4xx)."""


class Sim800lBackend:
    name = "sim800l"
    min_interval = 3.0

    def __init__(self, port, baud):
        self.modem = Modem(port, baud)

    def init(self):
        self.modem.init()

    def close(self):
        self.modem.close()

    def status(self):
        return self.modem.status()

    def send(self, job):
        try:
            refs = self.modem.send_sms(job["to"], job["message"])
        except ValueError as e:
            raise PermanentError(str(e))
        except ModemError as e:
            raise PermanentError(str(e)) if "CMS ERROR" in str(e) else TransientError(str(e))
        except Exception as e:  # serial, OSError, Timeout
            raise TransientError(str(e))
        return {"status": "sent", "refs": refs}


class HttpSmsBackend:
    """Reenvía a httpSMS. El Android hace el envío y avisa por webhook."""
    name = "httpsms"
    min_interval = 0.5  # el ritmo real lo controla httpSMS (Settings → send rate)

    def __init__(self, api_key, sender, base_url="https://api.httpsms.com"):
        if not api_key or not sender:
            raise SystemExit("Faltan HTTPSMS_API_KEY y/o HTTPSMS_FROM")
        self.api_key = api_key
        self.sender = normalize_number(sender)
        self.base = base_url.rstrip("/")
        self.phone = {"online": None, "since": None}  # lo actualizan los heartbeats

    def init(self):
        pass

    def close(self):
        pass

    def status(self):
        return {"from": self.sender, "server": self.base, "phone": dict(self.phone)}

    def send(self, job):
        body = json.dumps({
            "from": self.sender,
            "to": job["to"],
            "content": job["message"],
            "request_id": job["id"],
        }).encode()
        req = urllib.request.Request(
            self.base + "/v1/messages/send", data=body, method="POST",
            headers={
                "x-api-key": self.api_key,
                "Content-Type": "application/json",
                "Accept": "application/json",
            },
        )
        try:
            with urllib.request.urlopen(req, timeout=20) as r:
                resp = json.loads(r.read() or b"{}")
        except urllib.error.HTTPError as e:
            detail = e.read().decode(errors="replace")[:300]
            msg = f"httpSMS {e.code}: {detail}"
            raise TransientError(msg) if e.code >= 500 or e.code == 429 else PermanentError(msg)
        except (urllib.error.URLError, TimeoutError, OSError) as e:
            raise TransientError(f"sin conexión con httpSMS: {e}")
        data = resp.get("data") or {}
        return {"status": "submitted", "provider_id": data.get("id"),
                "provider_status": data.get("status")}


def b64url_decode(s):
    return base64.urlsafe_b64decode(s + "=" * (-len(s) % 4))


def verify_jwt_hs256(token, key):
    """Valida un JWT HS256 sin dependencias. Devuelve el payload o lanza ValueError."""
    try:
        h64, p64, s64 = token.split(".")
        header = json.loads(b64url_decode(h64))
        payload = json.loads(b64url_decode(p64))
        sig = b64url_decode(s64)
    except Exception:
        raise ValueError("JWT mal formado")
    if header.get("alg") != "HS256":
        raise ValueError("algoritmo no permitido")
    expected = hmac.new(key.encode(), f"{h64}.{p64}".encode(), hashlib.sha256).digest()
    if not hmac.compare_digest(sig, expected):
        raise ValueError("firma inválida")
    now = time.time()
    if "exp" in payload and now > payload["exp"] + 60:
        raise ValueError("JWT expirado")
    if "nbf" in payload and now < payload["nbf"] - 60:
        raise ValueError("JWT aún no válido")
    return payload


# Evento de httpSMS → estado del job
EVENT_STATUS = {
    "message.phone.sent": "sent",
    "message.phone.delivered": "delivered",
    "message.send.failed": "failed",
    "message.send.expired": "expired",
}
STATUS_RANK = {"queued": 0, "retrying": 0, "sending": 1, "submitted": 2,
               "sent": 3, "delivered": 4, "failed": 4, "expired": 4}


class Service:
    MAX_ATTEMPTS = 3

    def __init__(self, backend):
        self.backend = backend
        self.q = queue.Queue()
        self.jobs = collections.OrderedDict()
        self.by_provider = {}
        self.jobs_lock = threading.Lock()
        self.ready = False
        self.last_status = {}
        self.last_error = None

    @staticmethod
    def now():
        return time.strftime("%Y-%m-%dT%H:%M:%S")

    def enqueue(self, to, message):
        job = {
            "id": uuid.uuid4().hex[:12],
            "to": normalize_number(to),
            "message": message,
            "status": "queued",
            "attempts": 0,
            "created": self.now(),
        }
        with self.jobs_lock:
            self.jobs[job["id"]] = job
            while len(self.jobs) > 2000:
                old_id, old = self.jobs.popitem(last=False)
                self.by_provider.pop(old.get("provider_id"), None)
        self.q.put(job["id"])
        return job

    def get(self, job_id):
        with self.jobs_lock:
            j = self.jobs.get(job_id)
            return dict(j) if j else None

    # --- webhooks de httpSMS ----------------------------------------------
    def handle_event(self, ev):
        etype = ev.get("type", "")
        data = ev.get("data") or {}
        if etype.startswith("phone.heartbeat.") and isinstance(self.backend, HttpSmsBackend):
            self.backend.phone = {"online": etype.endswith(".online"), "since": ev.get("time")}
            log.info("teléfono %s", "en línea" if self.backend.phone["online"] else "FUERA DE LÍNEA")
            return
        new = EVENT_STATUS.get(etype)
        if not new:
            log.debug("evento ignorado: %s", etype)
            return
        with self.jobs_lock:
            job = self.jobs.get(data.get("request_id") or "") \
                or self.jobs.get(self.by_provider.get(data.get("id"), ""))
            if not job:
                log.info("evento %s de un mensaje que no es de esta instancia (%s)", etype, data.get("id"))
                return
            # los eventos pueden llegar desordenados: nunca retroceder de estado
            if STATUS_RANK.get(new, 0) >= STATUS_RANK.get(job["status"], 0):
                job["status"] = new
            job[new] = data.get("timestamp") or ev.get("time")
            if data.get("error_message"):
                job["error"] = data["error_message"]
        log.info("%s → %s", job["id"], new)

    # --- worker -----------------------------------------------------------
    def _ensure_backend(self):
        while not self.ready:
            try:
                self.backend.init()
                self.last_status = self.backend.status()
                self.ready = True
                self.last_error = None
            except Exception as e:
                self.last_error = str(e)
                log.error("init de %s falló: %s — reintento en 15 s", self.backend.name, e)
                self.backend.close()
                time.sleep(15)

    def worker(self):
        last_sent = 0.0
        while True:
            self._ensure_backend()
            try:
                job_id = self.q.get(timeout=60)
            except queue.Empty:
                try:
                    self.last_status = self.backend.status()
                except Exception as e:
                    log.warning("%s dejó de responder: %s", self.backend.name, e)
                    self.ready = False
                continue
            job = self.jobs.get(job_id)
            if not job:
                continue
            wait = self.backend.min_interval - (time.monotonic() - last_sent)
            if wait > 0:
                time.sleep(wait)
            job["attempts"] += 1
            job["status"] = "sending"
            try:
                result = self.backend.send(job)
                with self.jobs_lock:
                    # un webhook pudo llegar antes de que regresara la respuesta
                    if STATUS_RANK.get(result["status"], 0) >= STATUS_RANK.get(job["status"], 0):
                        job["status"] = result["status"]
                    job.update({k: v for k, v in result.items() if k != "status"})
                    job[result["status"]] = job.get(result["status"]) or self.now()
                    job.pop("error", None)
                    if job.get("provider_id"):
                        self.by_provider[job["provider_id"]] = job["id"]
                log.info("%s %s a %s", job_id, result["status"], job["to"])
            except PermanentError as e:
                job["status"], job["error"] = "failed", str(e)
                log.error("falló %s sin reintento: %s", job_id, e)
            except Exception as e:
                job["error"] = str(e)
                log.error("falló %s (intento %d): %s", job_id, job["attempts"], e)
                if isinstance(self.backend, Sim800lBackend):
                    self.ready = False
                if job["attempts"] < self.MAX_ATTEMPTS:
                    job["status"] = "retrying"
                    threading.Timer(10 * job["attempts"], self.q.put, args=(job_id,)).start()
                else:
                    job["status"] = "failed"
            last_sent = time.monotonic()


def make_handler(svc, token, webhook_key):
    class H(BaseHTTPRequestHandler):
        def log_message(self, fmt, *args):
            log.debug("http %s", fmt % args)

        def _json(self, code, obj):
            body = json.dumps(obj, ensure_ascii=False).encode()
            self.send_response(code)
            self.send_header("Content-Type", "application/json; charset=utf-8")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def _body(self):
            n = int(self.headers.get("Content-Length") or 0)
            if n > 256 * 1024:
                raise ValueError("cuerpo demasiado grande")
            return json.loads(self.rfile.read(n) or b"{}")

        def _auth(self):
            if not token:
                return True
            got = self.headers.get("Authorization", "")
            if hmac.compare_digest(got, f"Bearer {token}"):
                return True
            self._json(401, {"error": "token inválido"})
            return False

        def do_GET(self):
            if not self._auth():
                return
            if self.path == "/health":
                return self._json(200, {
                    "backend": svc.backend.name,
                    "ready": svc.ready,
                    "queued": svc.q.qsize(),
                    "status": svc.last_status if svc.backend.name == "sim800l" else svc.backend.status(),
                    "error": svc.last_error,
                })
            m = re.fullmatch(r"/jobs/([0-9a-f]+)", self.path)
            if m:
                j = svc.get(m.group(1))
                return self._json(200, j) if j else self._json(404, {"error": "no existe"})
            self._json(404, {"error": "ruta desconocida"})

        def do_POST(self):
            if self.path == "/webhooks/httpsms":
                return self._webhook()
            if not self._auth():
                return
            if self.path != "/send":
                return self._json(404, {"error": "ruta desconocida"})
            try:
                data = self._body()
                to = data.get("to")
                msg = (data.get("message") or "").strip()
                if not to or not msg:
                    raise ValueError("faltan 'to' y/o 'message'")
                targets = to if isinstance(to, list) else [to]
                for t in targets:
                    normalize_number(t)  # valida todos antes de encolar
                jobs = [svc.enqueue(t, msg) for t in targets]
            except (ValueError, json.JSONDecodeError) as e:
                return self._json(400, {"error": str(e)})
            self._json(202, {"jobs": [{"id": j["id"], "to": j["to"]} for j in jobs]})

        def _webhook(self):
            if not webhook_key:
                return self._json(404, {"error": "webhook no configurado"})
            auth = self.headers.get("Authorization", "")
            try:
                if not auth.startswith("Bearer "):
                    raise ValueError("falta Authorization")
                verify_jwt_hs256(auth[7:], webhook_key)
            except ValueError as e:
                log.warning("webhook rechazado: %s", e)
                return self._json(401, {"error": "firma inválida"})
            try:
                svc.handle_event(self._body())
            except (ValueError, json.JSONDecodeError) as e:
                return self._json(400, {"error": str(e)})
            self._json(200, {"ok": True})

    return H


def build_backend(a):
    if a.backend == "httpsms":
        return HttpSmsBackend(
            os.environ.get("HTTPSMS_API_KEY"),
            os.environ.get("HTTPSMS_FROM"),
            os.environ.get("HTTPSMS_URL", "https://api.httpsms.com"),
        )
    if not a.port:
        sys.exit("Indica el puerto: --port /dev/cu.usbserial-XXXX o SMSD_PORT")
    return Sim800lBackend(a.port, a.baud)


def main():
    ap = argparse.ArgumentParser(description="Servicio local de avisos SMS")
    ap.add_argument("--backend", choices=["httpsms", "sim800l"],
                    default=os.environ.get("SMSD_BACKEND", "httpsms"))
    ap.add_argument("--port", default=os.environ.get("SMSD_PORT"))
    ap.add_argument("--baud", type=int, default=int(os.environ.get("SMSD_BAUD", 9600)))
    ap.add_argument("-v", "--verbose", action="store_true")
    sub = ap.add_subparsers(dest="cmd", required=True)
    s = sub.add_parser("serve")
    s.add_argument("--host", default=os.environ.get("SMSD_HOST", "127.0.0.1"))
    s.add_argument("--http", type=int, default=int(os.environ.get("SMSD_HTTP", 8025)))
    sub.add_parser("status")
    for name in ("test", "send"):
        p = sub.add_parser(name)
        p.add_argument("to")
        p.add_argument("message")
    a = ap.parse_args()

    logging.basicConfig(
        level=logging.DEBUG if a.verbose else logging.INFO,
        format="%(asctime)s %(levelname)s %(message)s",
    )

    if a.cmd == "send":
        url = os.environ.get("SMSD_URL", "http://127.0.0.1:8025").rstrip("/") + "/send"
        req = urllib.request.Request(
            url, data=json.dumps({"to": a.to, "message": a.message}).encode(),
            headers={"Content-Type": "application/json"},
        )
        if os.environ.get("SMSD_TOKEN"):
            req.add_header("Authorization", "Bearer " + os.environ["SMSD_TOKEN"])
        try:
            with urllib.request.urlopen(req, timeout=10) as r:
                print(r.read().decode())
        except urllib.error.HTTPError as e:
            sys.exit(f"{e.code}: {e.read().decode()}")
        return

    backend = build_backend(a)

    if a.cmd == "status":
        backend.init()
        print(json.dumps(backend.status(), indent=2, ensure_ascii=False))
    elif a.cmd == "test":
        backend.init()
        job = {"id": uuid.uuid4().hex[:12], "to": normalize_number(a.to), "message": a.message}
        print(json.dumps(backend.send(job), indent=2, ensure_ascii=False))
    elif a.cmd == "serve":
        token = os.environ.get("SMSD_TOKEN")
        webhook_key = os.environ.get("HTTPSMS_WEBHOOK_KEY")
        if webhook_key and not token:
            sys.exit("Con webhook expuesto a internet, define también SMSD_TOKEN")
        svc = Service(backend)
        threading.Thread(target=svc.worker, daemon=True).start()
        srv = ThreadingHTTPServer((a.host, a.http), make_handler(svc, token, webhook_key))
        log.info("backend %s — escuchando en http://%s:%d%s", backend.name, a.host, a.http,
                 " (webhook /webhooks/httpsms activo)" if webhook_key else "")
        try:
            srv.serve_forever()
        except KeyboardInterrupt:
            pass


if __name__ == "__main__":
    main()
