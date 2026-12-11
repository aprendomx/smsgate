package mx.aprendo.smsgate.ui

import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.PrimaryTabRow
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Tab
import androidx.compose.material3.Text
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import mx.aprendo.smsgate.ConnectionState
import mx.aprendo.smsgate.service.GatewayService

class MainActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        setContent {
            val dark = isSystemInDarkTheme()
            MaterialTheme(
                if (dark) darkColorScheme(primary = Color(0xFF5EEAD4)) else lightColorScheme(primary = Color(0xFF0F766E))
            ) { Main() }
        }
    }

    override fun onStart() {
        super.onStart()
        GatewayService.start(this) // por si el sistema detuvo el servicio
    }
}

@Composable
private fun Main() {
    var tab by rememberSaveable { mutableIntStateOf(0) }
    Scaffold { padding ->
        Column(Modifier.padding(padding)) {
            PrimaryTabRow(tab) {
                listOf("Conexión", "Mensajes", "Diagnóstico").forEachIndexed { i, title ->
                    Tab(tab == i, { tab = i }, text = { Text(title) })
                }
            }
            when (tab) {
                0 -> ConnectionTab(onIncomplete = { tab = 2 })
                1 -> MessagesTab()
                else -> DiagnosticsTab()
            }
        }
    }
}

fun describe(state: ConnectionState): String = when (state) {
    ConnectionState.Stopped -> "Detenido"
    ConnectionState.NoNetwork -> "Sin red"
    ConnectionState.Connecting -> "Conectando…"
    is ConnectionState.Connected -> if (state.polling) "Conectado (modo alterno)" else "Conectado"
    is ConnectionState.Waiting -> "Reconectando: ${state.reason}"
    ConnectionState.Unauthorized -> "Token inválido o revocado"
}
