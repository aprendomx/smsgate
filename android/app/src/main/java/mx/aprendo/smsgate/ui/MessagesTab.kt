package mx.aprendo.smsgate.ui

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import java.text.DateFormat
import java.util.Date
import kotlinx.coroutines.flow.combine
import mx.aprendo.smsgate.app
import mx.aprendo.smsgate.data.OutState

private data class Row(val key: String, val title: String, val content: String, val status: String, val at: Long)

@Composable
fun MessagesTab() {
    val dao = LocalContext.current.app.repository.dao
    val rows by remember {
        combine(dao.recentOutgoing(), dao.recentInbound(), dao.outbox()) { out, inbound, outbox ->
            val waiting = outbox.map { it.key }.toSet()
            val sent = out.map {
                Row(
                    "o" + it.id,
                    "Para ${it.to}",
                    it.content,
                    describe(it.state) + it.error?.let { e ->
                        ": $e"
                    }.orEmpty(),
                    it.receivedAt
                )
            }
            val received = inbound.map {
                val status = if ("inbound:${it.id}" in waiting) "Pendiente de entregar al servidor" else "Entregado al servidor"
                Row("i" + it.id, "De ${it.from}", it.content, status, it.at)
            }
            (sent + received).sortedByDescending { it.at }.take(100)
        }
    }.collectAsState(emptyList())

    if (rows.isEmpty()) {
        Text("Aún no hay mensajes", Modifier.padding(16.dp))
        return
    }
    val format = remember { DateFormat.getDateTimeInstance(DateFormat.SHORT, DateFormat.SHORT) }
    LazyColumn(Modifier.fillMaxSize()) {
        items(rows, { it.key }) {
            Column(Modifier.padding(16.dp, 12.dp)) {
                Text(it.title, style = MaterialTheme.typography.titleSmall)
                Text(it.content)
                Text("${format.format(Date(it.at))} · ${it.status}", style = MaterialTheme.typography.bodySmall)
            }
            HorizontalDivider()
        }
    }
}

private fun describe(state: OutState) = when (state) {
    OutState.RECEIVED -> "En cola"
    OutState.SENDING -> "Enviando"
    OutState.SENT -> "Enviado"
    OutState.DELIVERED -> "Entregado"
    OutState.FAILED -> "Falló"
}
