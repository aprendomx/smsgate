package mx.aprendo.smsgate.sms

import java.security.MessageDigest

/** Id de un SMS recibido: el mismo SMS produce siempre el mismo id. */
fun inboundId(from: String, atMs: Long, sim: Int?, content: String): String = MessageDigest.getInstance("SHA-256")
    .digest(listOf(from, atMs.toString(), sim?.toString().orEmpty(), content).joinToString("\u001f").toByteArray())
    .joinToString("") { "%02x".format(it) }
