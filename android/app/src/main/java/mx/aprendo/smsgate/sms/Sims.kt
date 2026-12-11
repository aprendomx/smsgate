package mx.aprendo.smsgate.sms

import android.Manifest
import android.annotation.SuppressLint
import android.content.Context
import android.content.pm.PackageManager
import android.telephony.SmsManager
import android.telephony.SubscriptionManager
import mx.aprendo.smsgate.protocol.SimInfo

fun Context.granted(permission: String) = checkSelfPermission(permission) == PackageManager.PERMISSION_GRANTED

/** SIMs activas; vacío si falta READ_PHONE_STATE. */
@SuppressLint("MissingPermission")
fun activeSims(context: Context): List<SimInfo> {
    if (!context.granted(Manifest.permission.READ_PHONE_STATE)) return emptyList()
    return context.getSystemService(SubscriptionManager::class.java)?.activeSubscriptionInfoList.orEmpty()
        .map { SimInfo(it.subscriptionId, it.simSlotIndex, it.carrierName?.toString().orEmpty()) }
}

/** SIM con la que se enviará, o null si la pedida no está activa o no hay ninguna. */
fun pickSim(context: Context, wanted: Int?): Int? {
    val sims = activeSims(context).map { it.id }
    val default = SmsManager.getDefaultSmsSubscriptionId().takeIf { it != SubscriptionManager.INVALID_SUBSCRIPTION_ID }
    if (wanted == null) return default ?: sims.firstOrNull()
    // Sin READ_PHONE_STATE no se puede comprobar: solo se acepta la predeterminada.
    return wanted.takeIf { it in sims || it == default }
}
