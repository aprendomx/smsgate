package mx.aprendo.smsgate.net

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow

/** Sigue la red predeterminada del teléfono. */
class NetworkMonitor(context: Context) {
    private val manager = context.getSystemService(ConnectivityManager::class.java)
    private val state = MutableStateFlow(manager.activeNetwork)
    val current: StateFlow<Network?> = state

    private val callback = object : ConnectivityManager.NetworkCallback() {
        override fun onAvailable(network: Network) {
            state.value = network
        }

        override fun onLost(network: Network) {
            state.compareAndSet(network, null)
        }
    }

    fun start() = manager.registerDefaultNetworkCallback(callback)

    fun stop() = manager.unregisterNetworkCallback(callback)
}

fun networkType(context: Context): String {
    val manager = context.getSystemService(ConnectivityManager::class.java)
    val caps = manager.getNetworkCapabilities(manager.activeNetwork)
    return when {
        caps?.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) == true -> "wifi"
        caps?.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) == true -> "cellular"
        else -> "other"
    }
}
