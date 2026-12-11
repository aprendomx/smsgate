package mx.aprendo.smsgate.protocol

import kotlin.random.Random

/** Esperas de 1 s a 60 s que se duplican, con jitter de ±50 %. */
class Backoff(private val random: Random = Random.Default) {
    private var failures = 0

    fun reset() {
        failures = 0
    }

    fun next(): Long {
        val base = (1000L shl failures.coerceAtMost(6)).coerceAtMost(60_000L)
        failures++
        return (base * random.nextDouble(0.5, 1.5)).toLong()
    }
}
