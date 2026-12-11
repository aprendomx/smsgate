package mx.aprendo.smsgate.sms

import mx.aprendo.smsgate.data.Kind
import mx.aprendo.smsgate.data.OutState
import mx.aprendo.smsgate.data.PartResult

/** Estado de un SMS según los resultados de sus partes en todos los intentos. */
data class Outcome(val state: OutState, val error: String? = null, val partsSent: Int = 0)

const val RESULT_SENT_OK = -1 // Activity.RESULT_OK
const val DELIVERY_OK = 0
const val DELIVERY_FAILED = 1

/**
 * Un SMS está enviado cuando un mismo intento envió todas sus partes, y entregado
 * cuando llegaron los acuses de todas. Los resultados pueden llegar en cualquier
 * orden, y los de un intento anterior siguen contando.
 */
fun evaluate(attempt: Int, partsTotal: Int, results: List<PartResult>): Outcome {
    val byAttempt = results.groupBy { it.attempt }

    fun count(a: Int, kind: Kind, code: Int) = byAttempt[a].orEmpty().count { it.kind == kind && it.code == code }

    val attempts = byAttempt.keys
    val partsSent = attempts.maxOfOrNull { count(it, Kind.SENT, RESULT_SENT_OK) } ?: 0
    if (attempts.any { count(it, Kind.DELIVERED, DELIVERY_OK) == partsTotal }) {
        return Outcome(OutState.DELIVERED, partsSent = partsTotal)
    }
    val sent = attempts.filter { count(it, Kind.SENT, RESULT_SENT_OK) == partsTotal }
    if (sent.isNotEmpty()) {
        return if (sent.all { count(it, Kind.DELIVERED, DELIVERY_FAILED) > 0 }) {
            Outcome(OutState.FAILED, "delivery_failed", partsTotal)
        } else {
            Outcome(OutState.SENT, partsSent = partsTotal)
        }
    }
    // Un fallo de un intento anterior no importa si el último sigue en curso.
    val failure = byAttempt[attempt].orEmpty().filter { it.kind == Kind.SENT && it.code != RESULT_SENT_OK }.minByOrNull { it.at }
    return if (failure != null) {
        Outcome(OutState.FAILED, sendError(failure.code), partsSent)
    } else {
        Outcome(OutState.SENDING, partsSent = partsSent)
    }
}

/** Traduce los códigos de SmsManager a los errores del protocolo. */
fun sendError(code: Int): String = when (code) {
    1 -> "sms_generic_failure"
    2 -> "sms_radio_off"
    4 -> "sms_no_service"
    5 -> "sms_limit_exceeded"
    else -> "sms_$code"
}

/**
 * Interpreta el estado de un acuse: [DELIVERY_OK], [DELIVERY_FAILED] o null si el
 * operador sigue intentando. Android avisa con RESULT_OK en los tres casos.
 */
fun deliveryResult(format: String?, status: Int): Int? = if (format == "3gpp2") {
    when ((status shr 24) and 0x03) {
        0 -> DELIVERY_OK
        2 -> null
        else -> DELIVERY_FAILED
    }
} else { // 3GPP TS 23.040, 9.2.3.15
    when {
        status < 0x20 -> DELIVERY_OK
        status < 0x40 -> null
        else -> DELIVERY_FAILED
    }
}
