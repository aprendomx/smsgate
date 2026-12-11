package mx.aprendo.smsgate.sms

import android.Manifest
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.telephony.SmsManager
import android.util.Log
import androidx.core.net.toUri
import kotlin.time.Duration.Companion.milliseconds
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import mx.aprendo.smsgate.App
import mx.aprendo.smsgate.data.Kind
import mx.aprendo.smsgate.data.OutState
import mx.aprendo.smsgate.data.Outgoing

const val RESULT_GRACE_MS = 5 * 60_000L
const val MAX_ATTEMPTS = 3

/** Qué hacer con un mensaje que aún no termina. */
sealed interface Step {
    data object Send : Step
    data class Fail(val error: String) : Step
    data class Wait(val ms: Long) : Step
}

/**
 * Decide el siguiente paso según "Proceso interrumpido durante un envío" de
 * docs/protocol.md: se prefiere un SMS duplicado a uno perdido.
 */
fun nextStep(m: Outgoing, process: String, processStart: Long, now: Long): Step = when {
    m.state == OutState.RECEIVED -> if (now >= m.expiresAt) Step.Fail("expired") else Step.Send
    now >= m.expiresAt -> Step.Fail("outcome_unknown")
    m.process == process -> Step.Wait(m.expiresAt - now)
    now < processStart + RESULT_GRACE_MS -> Step.Wait(minOf(processStart + RESULT_GRACE_MS, m.expiresAt) - now)
    m.attempt >= MAX_ATTEMPTS -> Step.Fail("outcome_unknown")
    else -> Step.Send
}

/** Entrega a Android los mensajes de la cola local, uno por uno. */
class SmsSender(private val app: App) {
    private val repository = app.repository

    suspend fun run() = coroutineScope {
        val changes = Channel<Unit>(Channel.CONFLATED)
        launch { repository.dao.watchOpen().collect { changes.send(Unit) } }
        while (true) {
            var wait = Long.MAX_VALUE
            for (m in repository.dao.open()) {
                // expiresAt usa el reloj del servidor.
                val local = m.copy(expiresAt = m.expiresAt - app.clockOffset)
                when (val step = nextStep(local, app.processId, app.processStart, System.currentTimeMillis())) {
                    // Si se cancelara entre marcar el intento y enviarlo, el SMS se perdería.
                    Step.Send -> withContext(NonCancellable) { send(m) }
                    is Step.Fail -> repository.fail(m.id, step.error)
                    is Step.Wait -> wait = minOf(wait, step.ms)
                }
            }
            withTimeoutOrNull(wait.milliseconds) { changes.receive() }
        }
    }

    private suspend fun send(m: Outgoing) {
        if (!app.granted(Manifest.permission.SEND_SMS)) return repository.fail(m.id, "permission_denied")
        val sim = pickSim(app, m.sim) ?: return repository.fail(m.id, "sim_unavailable")
        val manager = app.getSystemService(SmsManager::class.java).createForSubscriptionId(sim)
        val parts = manager.divideMessage(m.content)
        val attempt = repository.startAttempt(m.id, parts.size, app.processId)
        Log.i("smsgate", "enviando ${m.id}, intento $attempt, ${parts.size} partes")
        try {
            manager.sendMultipartTextMessage(
                m.to,
                null,
                parts,
                ArrayList(parts.indices.map { resultIntent(app, m.id, attempt, it, Kind.SENT) }),
                ArrayList(parts.indices.map { resultIntent(app, m.id, attempt, it, Kind.DELIVERED) })
            )
        } catch (e: RuntimeException) { // número o SIM que el sistema rechaza
            Log.e("smsgate", "SmsManager rechazó ${m.id}: ${e.javaClass.simpleName}")
            repository.fail(m.id, "sms_generic_failure")
        }
    }
}

/**
 * Cada parte tiene su propio PendingIntent: los distinguen la URI y el request code.
 *
 * El de entrega es mutable porque Android agrega ahí el acuse del operador; sin
 * él, un "no entregado" llega igual que un "entregado". Es seguro porque el intent
 * nombra a un receiver propio y no exportado.
 */
private fun resultIntent(context: Context, id: String, attempt: Int, part: Int, kind: Kind): PendingIntent {
    val uri = "smsgate://result/$id/$attempt/$part/$kind".toUri()
    val intent = Intent(context, SmsResultReceiver::class.java).setData(uri)
    val mutability = if (kind == Kind.DELIVERED) PendingIntent.FLAG_MUTABLE else PendingIntent.FLAG_IMMUTABLE
    return PendingIntent.getBroadcast(context, uri.hashCode(), intent, mutability or PendingIntent.FLAG_UPDATE_CURRENT)
}
