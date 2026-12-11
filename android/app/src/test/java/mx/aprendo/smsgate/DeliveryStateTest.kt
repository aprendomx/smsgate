package mx.aprendo.smsgate

import mx.aprendo.smsgate.data.Kind
import mx.aprendo.smsgate.data.OutState
import mx.aprendo.smsgate.data.Outgoing
import mx.aprendo.smsgate.data.PartResult
import mx.aprendo.smsgate.sms.DELIVERY_FAILED
import mx.aprendo.smsgate.sms.DELIVERY_OK
import mx.aprendo.smsgate.sms.MAX_ATTEMPTS
import mx.aprendo.smsgate.sms.Outcome
import mx.aprendo.smsgate.sms.RESULT_GRACE_MS
import mx.aprendo.smsgate.sms.RESULT_SENT_OK
import mx.aprendo.smsgate.sms.Step
import mx.aprendo.smsgate.sms.deliveryResult
import mx.aprendo.smsgate.sms.evaluate
import mx.aprendo.smsgate.sms.nextStep
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class DeliveryStateTest {
    private fun sent(part: Int, code: Int = RESULT_SENT_OK, attempt: Int = 1) =
        PartResult("m", attempt, part, Kind.SENT, code, part.toLong())

    private fun delivered(part: Int, code: Int = DELIVERY_OK, attempt: Int = 1) =
        PartResult("m", attempt, part, Kind.DELIVERED, code, part.toLong())

    @Test
    fun `multiparte se envia y entrega cuando estan todas las partes`() {
        assertEquals(OutState.SENDING, evaluate(1, 2, emptyList()).state)
        assertEquals(Outcome(OutState.SENDING, partsSent = 1), evaluate(1, 2, listOf(sent(1))))
        assertEquals(Outcome(OutState.SENT, partsSent = 2), evaluate(1, 2, listOf(sent(1), sent(0))))
        assertEquals(OutState.SENT, evaluate(1, 2, listOf(sent(1), sent(0), delivered(0))).state)
        assertEquals(OutState.DELIVERED, evaluate(1, 2, listOf(sent(1), sent(0), delivered(0), delivered(1))).state)
        assertEquals("el acuse puede llegar antes", OutState.DELIVERED, evaluate(1, 1, listOf(delivered(0))).state)
    }

    @Test
    fun `una parte fallida hace fallar el mensaje`() {
        assertEquals(Outcome(OutState.FAILED, "sms_no_service", 1), evaluate(1, 3, listOf(sent(0), sent(1, 4))))
        assertEquals("sms_17", evaluate(1, 1, listOf(sent(0, 17))).error)
        val undelivered = listOf(sent(0), sent(1), delivered(0), delivered(1, DELIVERY_FAILED))
        assertEquals(Outcome(OutState.FAILED, "delivery_failed", 2), evaluate(1, 2, undelivered))
    }

    @Test
    fun `los intentos no mezclan sus partes`() {
        assertEquals(OutState.SENDING, evaluate(2, 2, listOf(sent(0), sent(1, attempt = 2))).state)
        assertEquals("el primer intento sí salió", OutState.SENT, evaluate(2, 1, listOf(sent(0), sent(0, 1, 2))).state)
        assertEquals("el segundo sigue en curso", OutState.SENDING, evaluate(2, 1, listOf(sent(0, 1))).state)
        assertEquals(OutState.FAILED, evaluate(2, 1, listOf(sent(0, 1, 2))).state)
        val mixed = listOf(sent(0), delivered(0, DELIVERY_FAILED), sent(0, attempt = 2))
        assertEquals("falta el acuse del segundo", OutState.SENT, evaluate(2, 1, mixed).state)
    }

    @Test
    fun `interpreta los acuses del operador`() {
        assertEquals(DELIVERY_OK, deliveryResult("3gpp", 0x00))
        assertNull("sigue intentando", deliveryResult("3gpp", 0x30))
        assertEquals(DELIVERY_FAILED, deliveryResult("3gpp", 0x40))
        assertEquals(DELIVERY_FAILED, deliveryResult("3gpp", 0x65))
        assertEquals(DELIVERY_OK, deliveryResult("3gpp2", 0x00020000))
        assertNull(deliveryResult("3gpp2", 0x02000000))
        assertEquals(DELIVERY_FAILED, deliveryResult("3gpp2", 0x03000000))
    }

    @Test
    fun `decide que hacer con un envio interrumpido`() {
        val start = 1_000_000L
        val limit = start + 10 * RESULT_GRACE_MS
        val m = Outgoing("m", "+52", "x", null, limit, OutState.SENDING, attempt = 1, process = "viejo", receivedAt = 0)

        fun step(m: Outgoing, now: Long) = nextStep(m, "actual", start, now)

        assertEquals(Step.Send, step(m.copy(state = OutState.RECEIVED, process = null), start))
        assertEquals(Step.Fail("expired"), step(m.copy(state = OutState.RECEIVED, process = null), limit))
        assertEquals(Step.Wait(RESULT_GRACE_MS), step(m, start))
        assertEquals(Step.Send, step(m, start + RESULT_GRACE_MS))
        assertEquals(Step.Fail("outcome_unknown"), step(m.copy(attempt = MAX_ATTEMPTS), start + RESULT_GRACE_MS))
        assertEquals(Step.Fail("outcome_unknown"), step(m, limit))
        assertEquals(
            "con el proceso vivo no se reenvía",
            Step.Wait(limit - start - 600_000),
            step(
                m.copy(process = "actual"),
                start + 600_000
            )
        )
    }
}
