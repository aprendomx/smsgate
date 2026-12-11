package mx.aprendo.smsgate.sms

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.provider.Telephony
import android.telephony.SmsMessage
import android.telephony.SubscriptionManager
import android.util.Log
import kotlinx.coroutines.launch
import mx.aprendo.smsgate.app
import mx.aprendo.smsgate.data.Kind
import mx.aprendo.smsgate.service.GatewayService

/** Ejecuta trabajo corto sin bloquear el hilo principal ni perder el broadcast. */
private fun BroadcastReceiver.async(context: Context, block: suspend () -> Unit) {
    val result = goAsync()
    context.app.scope.launch {
        try {
            block()
        } catch (e: Exception) {
            Log.e("smsgate", "procesar broadcast", e)
        } finally {
            result.finish()
        }
    }
}

/** Recibe los resultados de envío y los acuses de entrega de cada parte. */
class SmsResultReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val path = intent.data?.pathSegments?.takeIf { it.size == 4 } ?: return
        val (id, attempt, part, name) = path
        val kind = Kind.valueOf(name)
        val code = if (kind == Kind.SENT) resultCode else delivery(intent) ?: return
        async(context) { context.app.repository.addResult(id, attempt.toInt(), part.toInt(), kind, code) }
    }

    private fun delivery(intent: Intent): Int? {
        val format = intent.getStringExtra("format")
        // Algunos fabricantes no incluyen el acuse; entonces se confía en el aviso.
        val pdu = intent.getByteArrayExtra("pdu") ?: return DELIVERY_OK
        val message = runCatching { SmsMessage.createFromPdu(pdu, format) }.getOrNull() ?: return DELIVERY_OK
        return deliveryResult(format, message.status)
    }
}

/** Recibe los SMS entrantes. */
class SmsReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action != Telephony.Sms.Intents.SMS_RECEIVED_ACTION) return
        // Un broadcast trae todas las partes de un mismo SMS, ya en orden.
        val parts = Telephony.Sms.Intents.getMessagesFromIntent(intent).orEmpty().filterNotNull()
        val first = parts.firstOrNull() ?: return
        val from = first.originatingAddress?.takeIf { it.isNotBlank() } ?: "desconocido"
        val content = parts.joinToString("") { it.messageBody.orEmpty() }
        val sim = intent.getIntExtra(SubscriptionManager.EXTRA_SUBSCRIPTION_INDEX, SubscriptionManager.INVALID_SUBSCRIPTION_ID)
            .takeIf { it != SubscriptionManager.INVALID_SUBSCRIPTION_ID }
        async(context) {
            val added = context.app.repository.addInbound(from, content, sim, first.timestampMillis)
            Log.i("smsgate", "SMS recibido, ${parts.size} partes, nuevo=$added")
            GatewayService.start(context)
        }
    }
}
