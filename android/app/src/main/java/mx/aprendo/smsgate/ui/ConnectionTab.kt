package mx.aprendo.smsgate.ui

import android.Manifest
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts.RequestPermission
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
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import mx.aprendo.smsgate.BuildConfig
import mx.aprendo.smsgate.app
import mx.aprendo.smsgate.data.Pairing
import mx.aprendo.smsgate.protocol.pairingError
import mx.aprendo.smsgate.protocol.parsePairing
import mx.aprendo.smsgate.service.GatewayService
import mx.aprendo.smsgate.sms.granted

@Composable
fun ConnectionTab(onIncomplete: () -> Unit) {
    val context = LocalContext.current
    val app = context.app
    val pairing by app.settings.pairing.collectAsState()
    val state by app.connection.collectAsState()
    var url by remember(pairing) { mutableStateOf(pairing?.url.orEmpty()) }
    var token by remember(pairing) { mutableStateOf("") }
    var error by remember { mutableStateOf<String?>(null) }
    var scanning by remember { mutableStateOf(false) }

    fun connect(newUrl: String, newToken: String) {
        val cleanUrl = newUrl.trim().trimEnd('/')
        error = pairingError(cleanUrl, newToken.trim(), BuildConfig.DEBUG)
        if (error == null) {
            app.settings.save(Pairing(cleanUrl, newToken.trim()))
            GatewayService.start(context)
            if (!isReady(context)) onIncomplete()
        }
    }

    val camera = rememberLauncherForActivityResult(RequestPermission()) { ok ->
        if (ok) scanning = true else error = "Sin permiso de cámara: escribe la URL y el token"
    }

    if (scanning) {
        BackHandler { scanning = false }
        QrScanner(Modifier.fillMaxSize()) { text ->
            parsePairing(text)?.let { (u, t) ->
                scanning = false
                connect(u, t)
            }
        }
        return
    }

    Column(
        Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(16.dp),
        Arrangement.spacedBy(12.dp)
    ) {
        Text(describe(state), style = MaterialTheme.typography.headlineSmall)
        pairing?.let { Text(it.url) }
        Button({
            if (context.granted(Manifest.permission.CAMERA)) scanning = true else camera.launch(Manifest.permission.CAMERA)
        }, Modifier.fillMaxWidth()) { Text("Escanear QR") }
        Text("El QR lo genera el servidor con: smsgate phone add \"nombre\"", style = MaterialTheme.typography.bodySmall)
        OutlinedTextField(url, { url = it }, Modifier.fillMaxWidth(), label = { Text("URL del servidor") }, singleLine = true)
        OutlinedTextField(
            token,
            { token = it },
            Modifier.fillMaxWidth(),
            label = { Text(if (pairing == null) "Token del teléfono" else "Token nuevo") },
            singleLine = true,
            visualTransformation = PasswordVisualTransformation()
        )
        error?.let { Text(it, color = MaterialTheme.colorScheme.error) }
        OutlinedButton({ connect(url, token) }, Modifier.fillMaxWidth(), url.isNotBlank() && token.isNotBlank()) {
            Text("Conectar")
        }
        if (pairing != null) {
            OutlinedButton({ app.settings.save(null) }, Modifier.fillMaxWidth()) { Text("Desconectar y olvidar") }
        }
    }
}
