package mx.aprendo.smsgate

import android.app.Application
import android.content.Context
import androidx.room.Room
import java.util.UUID
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import mx.aprendo.smsgate.data.GatewayDb
import mx.aprendo.smsgate.data.Repository
import mx.aprendo.smsgate.data.Settings

class App : Application() {
    val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    /** Identifica este proceso, para reconocer los envíos que otro dejó a medias. */
    val processId: String = UUID.randomUUID().toString()
    val processStart: Long = System.currentTimeMillis()

    val repository by lazy { Repository(Room.databaseBuilder(this, GatewayDb::class.java, "gateway.db").build()) }
    val settings by lazy { Settings(this) }

    /** Estado de la conexión, para la UI y la notificación. */
    val connection = MutableStateFlow<ConnectionState>(ConnectionState.Stopped)

    /** Diferencia entre el reloj del servidor y el del teléfono. */
    @Volatile
    var clockOffset = 0L
}

sealed interface ConnectionState {
    data object Stopped : ConnectionState
    data object NoNetwork : ConnectionState
    data object Connecting : ConnectionState
    data class Connected(val polling: Boolean) : ConnectionState
    data class Waiting(val reason: String) : ConnectionState
    data object Unauthorized : ConnectionState
}

val Context.app: App get() = applicationContext as App
