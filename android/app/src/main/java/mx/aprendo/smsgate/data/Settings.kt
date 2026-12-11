package mx.aprendo.smsgate.data

import android.content.Context
import androidx.core.content.edit
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow

data class Pairing(val url: String, val token: String)

/** Guarda el emparejamiento en el almacenamiento privado, excluido de los respaldos. */
class Settings(context: Context) {
    private val prefs = context.getSharedPreferences("settings", Context.MODE_PRIVATE)
    private val state = MutableStateFlow(load())

    /** Emparejamiento actual; null si no hay o si el usuario desconectó. */
    val pairing: StateFlow<Pairing?> = state

    private fun load(): Pairing? {
        val url = prefs.getString("url", null) ?: return null
        val token = prefs.getString("token", null) ?: return null
        return Pairing(url, token)
    }

    fun save(p: Pairing?) {
        prefs.edit(commit = true) {
            putString("url", p?.url)
            putString("token", p?.token)
        }
        state.value = p
    }
}
