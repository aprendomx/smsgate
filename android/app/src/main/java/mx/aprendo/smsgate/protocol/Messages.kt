package mx.aprendo.smsgate.protocol

import java.time.Instant
import java.time.ZoneOffset
import java.time.format.DateTimeFormatter
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive

/** Mensajes de docs/protocol.md. */
val ProtocolJson = Json {
    ignoreUnknownKeys = true
    encodeDefaults = true
}

const val SUBPROTOCOL = "smsgate.v1"
const val CLOSE_REVOKED = 4003

sealed interface ServerMessage {
    val seq: Long
}

@Serializable
data class ConfigMessage(
    override val seq: Long,
    @SerialName("heartbeat_sec") val heartbeatSec: Int = 30,
    @SerialName("ack_timeout_sec") val ackTimeoutSec: Int = 15,
    @SerialName("server_time") val serverTime: String
) : ServerMessage

@Serializable
data class SendMessage(
    override val seq: Long,
    val id: String,
    val to: String,
    val content: String,
    val sim: Int? = null,
    @SerialName("expires_at") val expiresAt: String
) : ServerMessage

@Serializable
data class AckMessage(override val seq: Long, val ref: Long) : ServerMessage

@Serializable
data class ErrorMessage(override val seq: Long, val ref: Long, val code: String, val message: String = "") : ServerMessage

/** Interpreta un mensaje del servidor; null si es ilegible o de un tipo desconocido. */
fun parseServerMessage(text: String): ServerMessage? = try {
    val json = ProtocolJson.parseToJsonElement(text).jsonObject
    when (json["type"]?.jsonPrimitive?.content) {
        "config" -> ProtocolJson.decodeFromJsonElement<ConfigMessage>(json).also { parseTime(it.serverTime) }
        "send" -> ProtocolJson.decodeFromJsonElement<SendMessage>(json).also { parseTime(it.expiresAt) }
        "ack" -> ProtocolJson.decodeFromJsonElement<AckMessage>(json)
        "error" -> ProtocolJson.decodeFromJsonElement<ErrorMessage>(json)
        else -> null
    }
} catch (_: SerializationException) {
    null
} catch (_: IllegalArgumentException) {
    null
} catch (_: java.time.DateTimeException) {
    null
}

@Serializable
data class StatusPayload(
    val id: String,
    val status: String,
    val error: String? = null,
    @SerialName("parts_sent") val partsSent: Int,
    @SerialName("parts_total") val partsTotal: Int,
    val at: String
)

@Serializable
data class InboundPayload(val id: String, val from: String, val content: String, val sim: Int?, val at: String)

@Serializable
data class SimInfo(val id: Int, val slot: Int, val carrier: String, val number: String? = null)

@Serializable
data class HeartbeatPayload(
    val battery: Int?,
    val charging: Boolean,
    val signal: Int?,
    val network: String,
    val sims: List<SimInfo>,
    @SerialName("app_version") val appVersion: String
)

@Serializable
private data class AckPayload(val ref: Long)

inline fun <reified T> payload(value: T): JsonObject = ProtocolJson.encodeToJsonElement(value).jsonObject

fun ackPayload(ref: Long): JsonObject = payload(AckPayload(ref))

/** Arma el mensaje final: el seq depende de la conexión, por eso no se guarda con el payload. */
fun frame(type: String, seq: Long, payload: JsonObject): String = JsonObject(
    mapOf("type" to JsonPrimitive(type), "seq" to JsonPrimitive(seq)) + payload
).toString()

private val timeFormat = DateTimeFormatter.ofPattern("yyyy-MM-dd'T'HH:mm:ss.SSS'Z'").withZone(ZoneOffset.UTC)

fun formatTime(ms: Long): String = timeFormat.format(Instant.ofEpochMilli(ms))

fun parseTime(text: String): Long = Instant.parse(text).toEpochMilli()
