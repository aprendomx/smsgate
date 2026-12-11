package mx.aprendo.smsgate.protocol

/**
 * Numeración y acks de una conexión. Los seq y las referencias no sobreviven a
 * ella: con un Link nuevo, todo lo pendiente vuelve a estar por enviar.
 */
class Link {
    private var seq = 0L
    private val refs = mutableMapOf<Long, String>()
    private val lastSent = mutableMapOf<String, Long>()

    var ackTimeoutMs = 15_000L

    fun nextSeq(): Long = ++seq

    /** Registra el envío de un pendiente y devuelve su seq. */
    fun sending(key: String, now: Long): Long = nextSeq().also {
        refs[it] = key
        lastSent.values.removeAll { sent -> now - sent >= ackTimeoutMs } // ya no cambian dueIn
        lastSent[key] = now
    }

    /** Milisegundos que faltan para (re)enviar un pendiente; 0 si ya toca. */
    fun dueIn(key: String, now: Long): Long {
        val last = lastSent[key] ?: return 0
        return (last + ackTimeoutMs - now).coerceAtLeast(0)
    }

    /**
     * Devuelve la clave confirmada, o null si el ref no es de un pendiente.
     * Conserva su hora de envío: la lista de pendientes tarda un momento en
     * actualizarse, y sin ella se reenviaría algo ya confirmado.
     */
    fun acked(ref: Long): String? = refs.remove(ref)?.also { key ->
        refs.values.removeAll { it == key }
    }
}
