package mx.aprendo.smsgate.net

import android.content.Context
import android.os.BatteryManager
import android.telephony.TelephonyManager
import mx.aprendo.smsgate.BuildConfig
import mx.aprendo.smsgate.protocol.HeartbeatPayload
import mx.aprendo.smsgate.sms.activeSims

fun heartbeat(context: Context): HeartbeatPayload {
    val battery = context.getSystemService(BatteryManager::class.java)
    return HeartbeatPayload(
        battery = battery.getIntProperty(BatteryManager.BATTERY_PROPERTY_CAPACITY).takeIf { it in 0..100 },
        charging = battery.isCharging,
        signal = context.getSystemService(TelephonyManager::class.java)?.signalStrength?.level,
        network = networkType(context),
        sims = activeSims(context),
        appVersion = BuildConfig.VERSION_NAME
    )
}
