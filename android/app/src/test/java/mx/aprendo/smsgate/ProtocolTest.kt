package mx.aprendo.smsgate

import kotlin.random.Random
import kotlinx.serialization.json.jsonObject
import mx.aprendo.smsgate.protocol.AckMessage
import mx.aprendo.smsgate.protocol.Backoff
import mx.aprendo.smsgate.protocol.ConfigMessage
import mx.aprendo.smsgate.protocol.ErrorMessage
import mx.aprendo.smsgate.protocol.InboundPayload
import mx.aprendo.smsgate.protocol.Link
import mx.aprendo.smsgate.protocol.ProtocolJson
import mx.aprendo.smsgate.protocol.SendMessage
import mx.aprendo.smsgate.protocol.ackPayload
import mx.aprendo.smsgate.protocol.formatTime
import mx.aprendo.smsgate.protocol.frame
import mx.aprendo.smsgate.protocol.pairingError
import mx.aprendo.smsgate.protocol.parsePairing
import mx.aprendo.smsgate.protocol.parseServerMessage
import mx.aprendo.smsgate.protocol.parseTime
import mx.aprendo.smsgate.protocol.payload
import mx.aprendo.smsgate.sms.inboundId
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ProtocolTest {
    @Test
    fun `lee los mensajes del servidor`() {
        val send = parseServerMessage(
            """{"type":"send","seq":2,"id":"a","to":"+525512345678","content":"ñ","sim":null,""" +
                """"expires_at":"2026-12-11T18:00:00.000Z","futuro":1}"""
        ) as SendMessage
        assertEquals("ñ", send.content)
        assertNull(send.sim)
        assertTrue(parseServerMessage("""{"type":"ack","seq":3,"ref":7}""") is AckMessage)
        assertTrue(parseServerMessage("""{"type":"error","seq":3,"ref":7,"code":"x","message":"y"}""") is ErrorMessage)
        val config = """{"type":"config","seq":1,"heartbeat_sec":30,"rate_per_min":10,"ack_timeout_sec":15,""" +
            """"server_time":"2026-12-10T18:00:00.000Z"}"""
        assertTrue(parseServerMessage(config) is ConfigMessage)
    }

    @Test
    fun `ignora lo ilegible y los tipos desconocidos`() {
        listOf(
            "",
            "x",
            "[]",
            "{}",
            """{"type":5}""",
            """{"type":"futuro","seq":1}""",
            """{"type":"ack","seq":1}""",
            """{"type":"send","seq":2,"id":"a","to":"1","content":"x","expires_at":"mañana"}"""
        ).forEach { assertNull(it, parseServerMessage(it)) }
    }

    @Test
    fun `arma los mensajes con type y seq`() {
        assertEquals("""{"type":"ack","seq":4,"ref":9}""", frame("ack", 4, ackPayload(9)))
        val body = payload(InboundPayload("i", "+52", "", null, formatTime(1_000)))
        val json = ProtocolJson.parseToJsonElement(frame("inbound", 1, body)).jsonObject
        assertEquals("\"1970-01-01T00:00:01.000Z\"", json["at"].toString())
        assertEquals("\"\"", json["content"].toString())
        assertEquals(1_000, parseTime("1970-01-01T00:00:01Z"))
    }

    @Test
    fun `el id de un recibido coincide con el de fakephone`() {
        // Calculado con: printf '+525512345678\x1f1765389731000\x1f1\x1fOK ñ' | shasum -a 256
        assertEquals(INBOUND_VECTOR, inboundId("+525512345678", 1_765_389_731_000, 1, "OK ñ"))
    }

    @Test
    fun `reenvia sin ack y cualquiera de los acks basta`() {
        val link = Link().apply { ackTimeoutMs = 10 }
        assertEquals(0, link.dueIn("k", 0))
        val first = link.sending("k", 100)
        assertEquals(10, link.dueIn("k", 100))
        assertEquals(0, link.dueIn("k", 110))
        val second = link.sending("k", 110)
        assertTrue(second > first)
        assertEquals("k", link.acked(first))
        assertNull(link.acked(second))
        assertEquals("una conexión nueva reenvía todo", 0, Link().dueIn("k", 111))
    }

    @Test
    fun `un pendiente ya confirmado no se reenvia mientras la lista se actualiza`() {
        val link = Link().apply { ackTimeoutMs = 10 }
        link.acked(link.sending("k", 100))
        assertEquals(9, link.dueIn("k", 101))
    }

    @Test
    fun `backoff crece hasta 60 s y se reinicia`() {
        val backoff = Backoff(Random(1))
        repeat(50) { i ->
            val base = minOf(1000L shl minOf(i, 6), 60_000L)
            assertTrue(backoff.next() in base / 2..base * 3 / 2)
        }
        backoff.reset()
        assertTrue(backoff.next() <= 1500)
    }

    @Test
    fun `lee el QR y valida la conexion`() {
        val token = "sgp_abc-_"
        assertEquals(
            "https://sms.example.com" to token,
            parsePairing("smsgate://pair?token=$token&url=https%3A%2F%2Fsms.example.com")
        )
        listOf("", "https://x", "smsgate://otro?url=a&token=b", "smsgate://pair?url=a", "smsgate://pair").forEach {
            assertNull(it, parsePairing(it))
        }
        assertNull(pairingError("https://a.mx", token, false))
        assertNull(pairingError("http://192.168.1.5:8080", token, true))
        assertNotNull(pairingError("http://a.mx", token, false))
        assertNotNull(pairingError("a.mx", token, true))
        assertNotNull(pairingError("https://a.mx", "sgk_x", true))
    }
}

private const val INBOUND_VECTOR = "e6a424a79dbf2b498402383656cc3335b1a625d327e5950f86917feb5b78ba63"
