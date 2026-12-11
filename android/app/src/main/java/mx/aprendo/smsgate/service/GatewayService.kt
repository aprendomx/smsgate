package mx.aprendo.smsgate.service

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.IBinder
import android.os.PowerManager
import android.util.Log
import kotlin.time.Duration.Companion.hours
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.launch
import mx.aprendo.smsgate.ConnectionState
import mx.aprendo.smsgate.R
import mx.aprendo.smsgate.app
import mx.aprendo.smsgate.net.Gateway
import mx.aprendo.smsgate.net.NetworkMonitor
import mx.aprendo.smsgate.sms.SmsSender
import mx.aprendo.smsgate.ui.MainActivity
import mx.aprendo.smsgate.ui.describe

private const val CHANNEL = "gateway"
private const val NOTIFICATION_ID = 1

/** Mantiene viva la conexión. Es de tipo remoteMessaging; ver docs/android.md. */
class GatewayService : Service() {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private lateinit var network: NetworkMonitor
    private lateinit var wakeLock: PowerManager.WakeLock

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        getSystemService(NotificationManager::class.java).createNotificationChannel(
            NotificationChannel(CHANNEL, "Conexión con el servidor", NotificationManager.IMPORTANCE_LOW)
        )
        startForeground(NOTIFICATION_ID, notification(app.connection.value), ServiceInfo.FOREGROUND_SERVICE_TYPE_REMOTE_MESSAGING)

        // Sin esto la CPU se duerme con la pantalla apagada y se atrasan los heartbeats.
        wakeLock = getSystemService(PowerManager::class.java).newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "smsgate:gateway")
        wakeLock.acquire()
        network = NetworkMonitor(this)
        network.start()

        scope.launch { SmsSender(app).run() }
        scope.launch {
            app.settings.pairing.collectLatest { if (it == null) stopSelf() else Gateway(app, network).run(it) }
        }
        scope.launch {
            app.connection.collect {
                getSystemService(NotificationManager::class.java).notify(NOTIFICATION_ID, notification(it))
            }
        }
        scope.launch {
            while (true) {
                app.repository.purge()
                delay(24.hours)
            }
        }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int = START_STICKY

    override fun onDestroy() {
        scope.cancel()
        network.stop()
        wakeLock.release()
        app.connection.value = ConnectionState.Stopped
        super.onDestroy()
    }

    private fun notification(state: ConnectionState): Notification = Notification.Builder(this, CHANNEL)
        .setSmallIcon(R.drawable.ic_notification)
        .setContentTitle("smsgate")
        .setContentText(describe(state))
        .setOngoing(true)
        .setOnlyAlertOnce(true)
        .setContentIntent(
            PendingIntent.getActivity(this, 0, Intent(this, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE)
        )
        .build()

    companion object {
        /** Inicia el servicio si hay emparejamiento. Es seguro llamarlo si ya corre. */
        fun start(context: Context) {
            if (context.app.settings.pairing.value == null) return
            try {
                context.startForegroundService(Intent(context, GatewayService::class.java))
            } catch (e: IllegalStateException) { // ForegroundServiceStartNotAllowedException
                Log.e("smsgate", "Android no permitió iniciar el servicio en segundo plano", e)
            }
        }
    }
}

/** Reinicia el servicio al encender el teléfono o actualizar la app. */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action == Intent.ACTION_BOOT_COMPLETED || intent.action == Intent.ACTION_MY_PACKAGE_REPLACED) {
            Log.i("smsgate", "inicio por ${intent.action}")
            GatewayService.start(context)
        }
    }
}
