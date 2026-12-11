package mx.aprendo.smsgate.data

import androidx.room.withTransaction
import mx.aprendo.smsgate.protocol.InboundPayload
import mx.aprendo.smsgate.protocol.ProtocolJson
import mx.aprendo.smsgate.protocol.SendMessage
import mx.aprendo.smsgate.protocol.StatusPayload
import mx.aprendo.smsgate.protocol.formatTime
import mx.aprendo.smsgate.protocol.parseTime
import mx.aprendo.smsgate.sms.Outcome
import mx.aprendo.smsgate.sms.evaluate
import mx.aprendo.smsgate.sms.inboundId

/** Prefijo de los SMS de prueba: nacen en el teléfono y el servidor no los conoce. */
const val LOCAL_PREFIX = "local-"

/** Operaciones de la cola local. Cada cambio de estado y su aviso al servidor son una sola transacción. */
class Repository(private val db: GatewayDb, private val now: () -> Long = System::currentTimeMillis) {
    val dao = db.dao()

    /** Guarda un send. Si ya existía, vuelve a avisar su último estado en lugar de enviarlo otra vez. */
    suspend fun accept(m: SendMessage) = db.withTransaction {
        val row = Outgoing(m.id, m.to, m.content, m.sim, parseTime(m.expiresAt), OutState.RECEIVED, receivedAt = now())
        if (dao.insert(row) == -1L) {
            dao.outgoing(m.id)?.let { report(it, dao.results(it.id).count { r -> r.kind == Kind.SENT && r.code == -1 }) }
        }
    }

    suspend fun addLocal(to: String, content: String) {
        dao.insert(Outgoing("$LOCAL_PREFIX${now()}", to, content, null, now() + 3_600_000, OutState.RECEIVED, receivedAt = now()))
    }

    /** Marca el inicio de un intento, justo antes de llamar a SmsManager. */
    suspend fun startAttempt(id: String, parts: Int, process: String): Int = db.withTransaction {
        val m = checkNotNull(dao.outgoing(id))
        val next = m.copy(state = OutState.SENDING, attempt = m.attempt + 1, partsTotal = parts, process = process)
        dao.update(next)
        next.attempt
    }

    suspend fun fail(id: String, error: String): Unit = db.withTransaction {
        dao.outgoing(id)?.let { advance(it, Outcome(OutState.FAILED, error)) } ?: Unit
    }

    /** Registra el resultado de una parte y recalcula el estado. */
    suspend fun addResult(id: String, attempt: Int, part: Int, kind: Kind, code: Int) = db.withTransaction {
        val m = dao.outgoing(id) ?: return@withTransaction
        if (dao.insert(PartResult(id, attempt, part, kind, code, now())) != -1L) {
            advance(m, evaluate(m.attempt, m.partsTotal, dao.results(id)))
        }
    }

    private suspend fun advance(m: Outgoing, to: Outcome) {
        if (!canMove(m.state, to.state)) return
        val next = m.copy(state = to.state, error = to.error)
        dao.update(next)
        report(next, to.partsSent)
    }

    private suspend fun report(m: Outgoing, partsSent: Int) {
        val status = when (m.state) {
            OutState.SENT -> "sent"
            OutState.DELIVERED -> "delivered"
            OutState.FAILED -> "failed"
            OutState.RECEIVED, OutState.SENDING -> return
        }
        if (m.id.startsWith(LOCAL_PREFIX)) return
        val body = StatusPayload(m.id, status, m.error, partsSent, m.partsTotal, formatTime(now()))
        dao.insert(OutboxItem("status:${m.id}:$status", "status", ProtocolJson.encodeToString(body), now()))
    }

    /** Guarda un SMS recibido; devuelve false si ya estaba. */
    suspend fun addInbound(from: String, content: String, sim: Int?, at: Long): Boolean = db.withTransaction {
        val m = Inbound(inboundId(from, at, sim, content), from, content, sim, at)
        if (dao.insert(m) == -1L) return@withTransaction false
        val body = InboundPayload(m.id, from, content, sim, formatTime(at))
        dao.insert(OutboxItem("inbound:${m.id}", "inbound", ProtocolJson.encodeToString(body), now()))
        true
    }

    /** Borra lo ya confirmado con más de 30 días. El protocolo exige recordar los ids al menos 7. */
    suspend fun purge() {
        val before = now() - 30L * 24 * 3_600_000
        dao.purgeOutgoing(before)
        dao.purgeResults()
        dao.purgeInbound(before)
        dao.purgeRejected(before)
    }
}

/** Solo se avanza; DELIVERED y FAILED son finales. */
fun canMove(from: OutState, to: OutState): Boolean = when (from) {
    OutState.DELIVERED, OutState.FAILED -> false
    else -> to.ordinal > from.ordinal
}
