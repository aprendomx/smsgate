package mx.aprendo.smsgate.ui

import android.Manifest
import android.annotation.SuppressLint
import android.content.Context
import android.content.Intent
import android.os.Build
import android.os.PowerManager
import android.provider.Settings
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts.RequestMultiplePermissions
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.core.net.toUri
import androidx.lifecycle.compose.LifecycleResumeEffect
import kotlinx.coroutines.launch
import mx.aprendo.smsgate.ConnectionState
import mx.aprendo.smsgate.app
import mx.aprendo.smsgate.sms.activeSims
import mx.aprendo.smsgate.sms.granted

private data class Need(val permission: String, val why: String)

private val needs = buildList {
    add(Need(Manifest.permission.SEND_SMS, "Enviar los SMS que pide el servidor"))
    add(Need(Manifest.permission.RECEIVE_SMS, "Reenviar al servidor los SMS recibidos"))
    add(Need(Manifest.permission.READ_PHONE_STATE, "Identificar y elegir la SIM"))
    if (Build.VERSION.SDK_INT >= 33) add(Need(Manifest.permission.POST_NOTIFICATIONS, "Mostrar el estado de la conexión"))
}

private fun batteryExempt(context: Context) =
    context.getSystemService(PowerManager::class.java).isIgnoringBatteryOptimizations(context.packageName)

@SuppressLint("BatteryLife") // la app no se distribuye en Google Play
private fun askBatteryExemption(context: Context) = context.startActivity(
    Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, "package:${context.packageName}".toUri())
)

/** Indica si la app ya tiene los permisos y la exención de batería. */
fun isReady(context: Context) = needs.all { context.granted(it.permission) } && batteryExempt(context)

@Composable
fun DiagnosticsTab() {
    val context = LocalContext.current
    var refresh by remember { mutableIntStateOf(0) }
    LifecycleResumeEffect(Unit) {
        refresh++ // los permisos pudieron cambiar en Ajustes
        onPauseOrDispose { }
    }
    Column(
        Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(16.dp),
        Arrangement.spacedBy(12.dp)
    ) {
        Permissions(context, refresh) { refresh++ }
        Battery(context, refresh)
        Sims(context, refresh)
        Rejected(context)
        TestSms(context)
    }
}

@Composable
private fun Title(text: String) = Text(text, style = MaterialTheme.typography.titleMedium)

@Composable
private fun Permissions(context: Context, refresh: Int, onChange: () -> Unit) {
    val missing = remember(refresh) { needs.filterNot { context.granted(it.permission) } }
    var asked by remember { mutableStateOf(false) }
    val request = rememberLauncherForActivityResult(RequestMultiplePermissions()) {
        asked = true
        onChange()
        if (!batteryExempt(context)) askBatteryExemption(context)
    }
    Title("Permisos")
    needs.forEach { Text((if (it in missing) "✗ " else "✓ ") + it.why) }
    if (missing.isEmpty()) return
    Button({
        request.launch(missing.map { it.permission }.toTypedArray())
    }, Modifier.fillMaxWidth()) { Text("Conceder permisos") }
    if (asked) {
        Text(
            "Si Android no los muestra, ábrelos en Ajustes. Si aparecen como restringidos: Info de la app → ⋮ → " +
                "Permitir configuración restringida.",
            style = MaterialTheme.typography.bodySmall
        )
        OutlinedButton({
            context.startActivity(Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, "package:${context.packageName}".toUri()))
        }, Modifier.fillMaxWidth()) { Text("Abrir Info de la app") }
    }
}

@Composable
private fun Battery(context: Context, refresh: Int) {
    val exempt = remember(refresh) { batteryExempt(context) }
    Title("Batería")
    if (exempt) {
        Text("✓ Sin restricciones")
        return
    }
    Text("✗ Android puede cortar la conexión para ahorrar batería")
    Button({ askBatteryExemption(context) }, Modifier.fillMaxWidth()) { Text("Quitar la restricción") }
}

@Composable
private fun Sims(context: Context, refresh: Int) {
    val sims = remember(refresh) { activeSims(context) }
    Title("SIMs")
    if (sims.isEmpty()) Text("Sin SIM activa, o falta el permiso para verla")
    sims.forEach { Text("Ranura ${it.slot + 1}: ${it.carrier} (id ${it.id})") }
}

@Composable
private fun Rejected(context: Context) {
    val outbox by remember { context.app.repository.dao.outbox() }.collectAsState(emptyList())
    val state by context.app.connection.collectAsState()
    val rejected = outbox.filter { it.error != null }
    val waiting = outbox.size - rejected.size
    Title("Cola hacia el servidor")
    Text(
        if (waiting ==
            0
        ) {
            "✓ Todo entregado"
        } else {
            "$waiting pendientes" + if (state is ConnectionState.Connected) "" else ", sin conexión"
        }
    )
    rejected.forEach { Text("✗ ${it.key}: ${it.error}", color = MaterialTheme.colorScheme.error) }
}

@Composable
private fun TestSms(context: Context) {
    var to by remember { mutableStateOf("") }
    var queued by remember { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    val pairing by context.app.settings.pairing.collectAsState()
    Title("SMS de prueba")
    OutlinedTextField(to, {
        to = it
        queued = false
    }, Modifier.fillMaxWidth(), label = { Text("Número de destino") }, singleLine = true)
    Button({
        scope.launch {
            context.app.repository.addLocal(to.trim(), "Prueba de smsgate")
            queued = true
        }
    }, Modifier.fillMaxWidth(), to.isNotBlank() && pairing != null) { Text("Enviar SMS de prueba") }
    Text(
        when {
            pairing == null -> "Conecta primero la app con el servidor"
            queued -> "En cola: revisa el resultado en Mensajes"
            else -> "Se cobra como un SMS normal"
        },
        style = MaterialTheme.typography.bodySmall
    )
}
