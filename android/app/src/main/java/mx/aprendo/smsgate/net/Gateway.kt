package mx.aprendo.smsgate.net

import android.util.Log
import java.io.IOException
import java.util.UUID
import java.util.concurrent.TimeUnit
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException
import kotlin.time.Duration.Companion.milliseconds
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.selects.onTimeout
import kotlinx.coroutines.selects.select
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import mx.aprendo.smsgate.App
import mx.aprendo.smsgate.ConnectionState
import mx.aprendo.smsgate.data.OutboxItem
import mx.aprendo.smsgate.data.Pairing
import mx.aprendo.smsgate.protocol.AckMessage
import mx.aprendo.smsgate.protocol.Backoff
import mx.aprendo.smsgate.protocol.CLOSE_REVOKED
import mx.aprendo.smsgate.protocol.ConfigMessage
import mx.aprendo.smsgate.protocol.ErrorMessage
import mx.aprendo.smsgate.protocol.Link
import mx.aprendo.smsgate.protocol.ProtocolJson
import mx.aprendo.smsgate.protocol.SUBPROTOCOL
import mx.aprendo.smsgate.protocol.SendMessage
import mx.aprendo.smsgate.protocol.ackPayload
import mx.aprendo.smsgate.protocol.frame
import mx.aprendo.smsgate.protocol.parseServerMessage
import mx.aprendo.smsgate.protocol.parseTime
import mx.aprendo.smsgate.protocol.payload
import okhttp3.Call
import okhttp3.Callback
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener

private const val WS_FAILURES_BEFORE_POLLING = 3
private const val RETRY_WS_MS = 10 * 60_000L
private const val UNAUTHORIZED_RETRY_MS = 15 * 60_000L
private const val STABLE_MS = 60_000L
private const val POLL_WAIT_SEC = 25

private class Unauthorized : IOException("token inválido o revocado")

private class Throttled(val waitMs: Long) : IOException("demasiados intentos fallidos")

/** Mantiene la conexión con el servidor, por WebSocket o long-polling. */
class Gateway(private val app: App, private val network: NetworkMonitor) {
    private val dao = app.repository.dao
    private val http = OkHttpClient.Builder()
        .pingInterval(20, TimeUnit.SECONDS)
        .connectTimeout(15, TimeUnit.SECONDS)
        .readTimeout(POLL_WAIT_SEC + 15L, TimeUnit.SECONDS)
        .build()

    private fun state(s: ConnectionState) {
        app.connection.value = s
    }

    suspend fun run(pairing: Pairing) {
        val backoff = Backoff()
        var wsFailures = 0
        while (true) {
            if (network.current.value == null) {
                state(ConnectionState.NoNetwork)
                network.current.first { it != null }
                backoff.reset()
            }
            val usedNetwork = network.current.value
            val polling = wsFailures >= WS_FAILURES_BEFORE_POLLING
            val start = System.currentTimeMillis()
            state(ConnectionState.Connecting)
            var opened = false
            val onOpen = {
                opened = true
                state(ConnectionState.Connected(polling))
            }
            var wait = 0L
            try {
                // Un cambio de red deja la conexión anterior sin salida: se corta de inmediato.
                coroutineScope {
                    val job = launch {
                        if (polling) {
                            withTimeoutOrNull(RETRY_WS_MS.milliseconds) { poll(pairing, onOpen) }
                        } else {
                            webSocket(pairing, onOpen)
                        }
                    }
                    val watch = launch {
                        network.current.first { it != usedNetwork }
                        job.cancel()
                    }
                    job.join()
                    watch.cancel()
                }
            } catch (e: Unauthorized) {
                state(ConnectionState.Unauthorized)
                wait = UNAUTHORIZED_RETRY_MS
            } catch (e: Throttled) {
                state(ConnectionState.Waiting(e.message.orEmpty()))
                wait = e.waitMs
            } catch (e: IOException) {
                Log.w("smsgate", "conexión terminada: ${e.javaClass.simpleName} ${e.message}")
                state(ConnectionState.Waiting(e.message ?: e.javaClass.simpleName))
            }
            val changed = network.current.value != usedNetwork
            wsFailures = when {
                polling -> WS_FAILURES_BEFORE_POLLING - 1 // toca probar el WebSocket una vez
                opened -> 0
                changed -> wsFailures
                else -> wsFailures + 1
            }
            if (changed || System.currentTimeMillis() - start >= STABLE_MS) backoff.reset()
            if (changed) continue
            if (wait == 0L) wait = backoff.next()
            withTimeoutOrNull(wait.milliseconds) { network.current.first { it != usedNetwork } }
        }
    }

    private fun request(p: Pairing, path: String) = Request.Builder()
        .url(p.url.trimEnd('/') + path)
        .header("Authorization", "Bearer ${p.token}")

    private fun failure(code: Int, retryAfter: String?): IOException = when (code) {
        401 -> Unauthorized()
        429 -> Throttled((retryAfter?.toLongOrNull() ?: 300) * 1000)
        else -> IOException("HTTP $code")
    }

    /** Estado del protocolo en una conexión. No es seguro para varios hilos. */
    private inner class Session {
        val link = Link()
        private var heartbeatMs = 30_000L
        private var lastHeartbeat = 0L

        /** Mensajes que toca enviar ahora. */
        fun due(outbox: List<OutboxItem>): List<String> {
            val now = System.currentTimeMillis()
            return buildList {
                if (now - lastHeartbeat >= heartbeatMs) {
                    lastHeartbeat = now
                    add(frame("heartbeat", link.nextSeq(), payload(heartbeat(app))))
                }
                for (item in outbox) {
                    if (link.dueIn(item.key, now) > 0) continue
                    val body = ProtocolJson.parseToJsonElement(item.payload).jsonObject
                    add(frame(item.type, link.sending(item.key, now), body))
                }
            }
        }

        fun nextWait(outbox: List<OutboxItem>): Long {
            val now = System.currentTimeMillis()
            val beat = lastHeartbeat + heartbeatMs - now
            return minOf(beat, outbox.minOfOrNull { link.dueIn(it.key, now) } ?: beat).coerceIn(1, heartbeatMs)
        }

        /** Procesa un mensaje y devuelve la respuesta, si hace falta. */
        suspend fun receive(text: String): String? {
            when (val m = parseServerMessage(text)) {
                is ConfigMessage -> {
                    heartbeatMs = m.heartbeatSec.coerceIn(5, 60) * 1000L
                    link.ackTimeoutMs = m.ackTimeoutSec.coerceAtLeast(5) * 1000L
                    app.clockOffset = parseTime(m.serverTime) - System.currentTimeMillis()
                }

                is SendMessage -> {
                    app.repository.accept(m) // el ack sale solo si ya quedó guardado
                    return frame("ack", link.nextSeq(), ackPayload(m.seq))
                }

                is AckMessage -> link.acked(m.ref)?.let { dao.confirm(it) }

                is ErrorMessage -> link.acked(m.ref)?.let { dao.reject(it, "${m.code}: ${m.message}") }

                null -> Log.w("smsgate", "mensaje del servidor ignorado")
            }
            return null
        }
    }

    @OptIn(ExperimentalCoroutinesApi::class) // onTimeout
    private suspend fun webSocket(p: Pairing, onOpen: () -> Unit): Unit = coroutineScope {
        val incoming = Channel<String>(Channel.UNLIMITED)
        val opened = Channel<Unit>(Channel.CONFLATED)
        val request = request(p, "/v1/phone/ws").header("Sec-WebSocket-Protocol", SUBPROTOCOL).build()
        val ws = http.newWebSocket(
            request,
            object : WebSocketListener() {
                override fun onOpen(webSocket: WebSocket, response: Response) {
                    opened.trySend(Unit)
                }

                override fun onMessage(webSocket: WebSocket, text: String) {
                    incoming.trySend(text)
                }

                override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
                    webSocket.close(1000, null)
                    incoming.close(if (code == CLOSE_REVOKED) Unauthorized() else IOException("cerrada: $code $reason"))
                }

                override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
                    val rejected = response?.takeIf { it.code != 101 }
                    incoming.close(
                        rejected?.let { failure(it.code, it.header("Retry-After")) } ?: t as? IOException ?: IOException(t)
                    )
                }
            }
        )
        val outbox = Channel<List<OutboxItem>>(Channel.CONFLATED)
        val observer = launch { dao.pending().collect { outbox.send(it) } }
        try {
            select {
                opened.onReceive { }
                incoming.onReceive { incoming.trySend(it) } // llegó antes que el aviso de apertura
            }
            onOpen()
            val session = Session()
            var pending = outbox.receive()
            while (true) {
                for (f in session.due(pending)) {
                    if (!ws.send(f)) throw IOException("conexión cerrada")
                }
                select {
                    incoming.onReceive { text -> session.receive(text)?.let { ws.send(it) } }
                    outbox.onReceive { pending = it }
                    onTimeout(session.nextWait(pending).milliseconds) { }
                }
            }
        } finally {
            observer.cancel()
            ws.cancel()
        }
    }

    private suspend fun poll(p: Pairing, onOpen: () -> Unit): Unit = coroutineScope {
        val id = UUID.randomUUID().toString()
        val session = Session()
        val lock = Mutex()
        val replies = mutableListOf<String>()
        var pending = dao.pending().first()

        suspend fun exchange(waitSec: Int) {
            val body = lock.withLock {
                val frames = replies + session.due(pending)
                replies.clear()
                buildJsonObject {
                    put("session", JsonPrimitive(id))
                    put("wait_sec", JsonPrimitive(waitSec))
                    put("messages", JsonArray(frames.map { ProtocolJson.parseToJsonElement(it) }))
                }
            }
            val messages = post(p, body)["messages"]?.jsonArray.orEmpty()
            onOpen()
            lock.withLock { messages.forEach { m -> session.receive(m.toString())?.let { replies.add(it) } } }
        }

        // Una petición aparte entrega lo nuevo sin esperar a que termine la larga.
        launch {
            dao.pending().collect { items ->
                val due = lock.withLock {
                    pending = items
                    items.any { session.link.dueIn(it.key, System.currentTimeMillis()) == 0L }
                }
                if (due) exchange(0)
            }
        }
        while (true) exchange(if (lock.withLock { replies.isEmpty() }) POLL_WAIT_SEC else 0)
    }

    private suspend fun post(p: Pairing, body: JsonObject): JsonObject = suspendCancellableCoroutine { cont ->
        val request = request(p, "/v1/phone/poll")
            .post(body.toString().toRequestBody("application/json".toMediaType()))
            .build()
        val call = http.newCall(request)
        cont.invokeOnCancellation { call.cancel() }
        call.enqueue(object : Callback {
            override fun onFailure(call: Call, e: IOException) {
                if (cont.isActive) cont.resumeWithException(e)
            }

            override fun onResponse(call: Call, response: Response) {
                val result = runCatching {
                    response.use {
                        if (!it.isSuccessful) throw failure(it.code, it.header("Retry-After"))
                        ProtocolJson.parseToJsonElement(it.body.string()).jsonObject
                    }
                }
                if (!cont.isActive) return
                result.fold({ cont.resume(it) }) { cont.resumeWithException(it as? IOException ?: IOException(it)) }
            }
        })
    }
}
