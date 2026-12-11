# App Android

`minSdk 31`, `targetSdk 36`. No usa Google Play Services.

## Teléfono dedicado

1. **Desactiva RCS** en la app de mensajes ("Chats RCS"). Con RCS activo, algunas
   respuestas no llegan como SMS y smsgate no las ve.
2. **Sin bloqueo de pantalla y sin PIN de SIM.** Tras un reinicio, la app arranca
   cuando el teléfono se desbloquea por primera vez. Con bloqueo, una actualización
   nocturna puede dejar el gateway detenido hasta que alguien lo desbloquee.
3. **Conectado a la corriente.** La app mantiene la CPU despierta (`WAKE_LOCK`).
4. Sube el límite de SMS de Android (ver abajo).

Configura un webhook con `phone.offline` para enterarte si algo de esto falla.

## Instalación

```bash
cd android && ./gradlew assembleDebug
adb install -r app/build/outputs/apk/debug/app-debug.apk
```

En Samsung, si `adb devices` no muestra el teléfono, desactiva Ajustes → Seguridad y
privacidad → Bloqueador automático, y activa Opciones de desarrollador → Depuración
por USB.

### Permisos de SMS y "configuración restringida"

`SEND_SMS` y `RECEIVE_SMS` son permisos "hard restricted": Android solo permite
concederlos si el instalador los autorizó. **`adb install` los autoriza por
defecto.** No uses la opción `--restrict-permissions`. Para comprobarlo:

```bash
adb shell dumpsys package mx.aprendo.smsgate | grep RESTRICTION_INSTALLER_EXEMPT
```

Si instalas el APK de otra forma, por ejemplo abriéndolo desde el navegador, Android
puede bloquear los permisos. En ese caso: Info de la app → ⋮ → **Permitir
configuración restringida**. Si la opción no aparece, reinstala con `adb`.

La verificación de desarrolladores de Google no afecta a `adb install`, según su
documentación de noviembre de 2026.

### Límite de SMS de Android

Android permite 30 SMS por minuto por app en las versiones actuales. Al superarlo
muestra un aviso en pantalla y los envíos esperan a que alguien responda. El
servidor limita a 10 por minuto, pero conviene dejar margen:

```bash
adb shell settings put global sms_outgoing_check_max_count 1000
adb shell settings put global sms_outgoing_check_interval_ms 60000
```

### Versión firmada

La versión release solo acepta `https://`; la debug también `http://`, para pruebas en
la red local. Crea la llave fuera del repo y respáldala: sin ella no podrás
actualizar la app sin desinstalarla.

```bash
keytool -genkeypair -v -keystore ~/smsgate.jks -alias smsgate -keyalg RSA -keysize 4096 -validity 10000
```

En `android/local.properties`, que git ignora:

```
smsgate.keystore=/Users/yo/smsgate.jks
smsgate.keystore.password=...
smsgate.key.alias=smsgate
smsgate.key.password=...
```

O con las variables `SMSGATE_KEYSTORE`, `SMSGATE_KEYSTORE_PASSWORD`,
`SMSGATE_KEY_ALIAS` y `SMSGATE_KEY_PASSWORD`. Después, `./gradlew assembleRelease`.
Para pasar de la versión debug a la release hay que desinstalar primero, porque
cambia la firma.

## Servicio en primer plano: `remoteMessaging`

| Tipo | Límite de tiempo | Inicio desde `BOOT_COMPLETED` | Decisión |
|---|---|---|---|
| `remoteMessaging` | ninguno documentado | permitido | **elegido** |
| `specialUse` | ninguno documentado | permitido | plan B |
| `dataSync` | 6 h cada 24 h | bloqueado desde Android 15 | descartado |

La documentación describe `remoteMessaging` como "Transfer text messages from one
device to another", que es lo que hace la app. `specialUse` es para casos que ningún
otro tipo cubre. Si una versión futura restringe `remoteMessaging`, el cambio está en
el manifest y en `GatewayService`.

Fuentes: [tipos](https://developer.android.com/develop/background-work/services/fgs/service-types),
[límites](https://developer.android.com/develop/background-work/services/fgs/timeout),
[cambios de Android 15](https://developer.android.com/about/versions/15/behavior-changes-15).

No se usa `LOCKED_BOOT_COMPLETED`: obligaría a guardar el token y los SMS fuera del
almacenamiento cifrado que depende del desbloqueo.

## Permisos

| Permiso | Para qué | Si se niega |
|---|---|---|
| `SEND_SMS` | enviar | los envíos fallan con `permission_denied` |
| `RECEIVE_SMS` | recibir | no llegan entrantes; los envíos funcionan |
| `READ_PHONE_STATE` | listar y elegir SIM | se usa la SIM predeterminada |
| `POST_NOTIFICATIONS` | notificación fija | el servicio funciona sin mostrarla |
| `CAMERA` | escanear el QR | se escriben la URL y el token |
| Exención de batería | conexión permanente | Android puede cortar la conexión |

`INTERNET`, `ACCESS_NETWORK_STATE`, `RECEIVE_BOOT_COMPLETED`, `WAKE_LOCK` y
`FOREGROUND_SERVICE_REMOTE_MESSAGING` se conceden al instalar.

## Acuses de entrega

Android avisa con `RESULT_OK` cada vez que llega un acuse, aunque este diga que el
SMS **no** se entregó. El resultado real viene en el extra `pdu`, que Android no puede
agregar a un PendingIntent inmutable. Por eso el de entrega usa `FLAG_MUTABLE`; es
seguro porque apunta a un receiver propio y no exportado. El de envío es inmutable.

## Datos en el teléfono

El token y la cola viven en el almacenamiento privado de la app, excluidos de los
respaldos. Lo ya confirmado se borra a los 30 días.

## Diagnóstico

```bash
adb logcat -s smsgate                                       # nunca incluye textos ni números
adb shell dumpsys activity services mx.aprendo.smsgate      # isForeground=true
```
