package mx.aprendo.smsgate.protocol

import java.net.URI
import java.net.URLDecoder

/** Lee el contenido del QR: `smsgate://pair?url=...&token=...`. Devuelve url y token. */
fun parsePairing(text: String): Pair<String, String>? {
    val uri = runCatching { URI(text.trim()) }.getOrNull() ?: return null
    if (uri.scheme != "smsgate" || uri.host != "pair") return null
    val query = uri.rawQuery.orEmpty().split("&").associate {
        it.substringBefore("=") to URLDecoder.decode(it.substringAfter("=", ""), "UTF-8")
    }
    return (query["url"] ?: return null) to (query["token"] ?: return null)
}

/** Devuelve el problema de una URL y un token, o null si sirven. */
fun pairingError(url: String, token: String, allowCleartext: Boolean): String? {
    val uri = runCatching { URI(url) }.getOrNull()
    return when {
        uri?.host == null || uri.scheme !in listOf("https", "http") -> "La URL debe ser como https://sms.example.com"
        uri.scheme == "http" && !allowCleartext -> "Esta versión solo acepta https://"
        !token.startsWith("sgp_") -> "El token debe empezar con sgp_"
        else -> null
    }
}
