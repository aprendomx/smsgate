package mx.aprendo.smsgate.data

import androidx.room.ColumnInfo
import androidx.room.Dao
import androidx.room.Database
import androidx.room.Entity
import androidx.room.Insert
import androidx.room.OnConflictStrategy
import androidx.room.PrimaryKey
import androidx.room.Query
import androidx.room.RoomDatabase
import androidx.room.Update
import kotlinx.coroutines.flow.Flow

enum class OutState { RECEIVED, SENDING, SENT, DELIVERED, FAILED }

enum class Kind { SENT, DELIVERED }

@Entity(tableName = "outgoing")
data class Outgoing(
    @PrimaryKey val id: String,
    @ColumnInfo(name = "to_number") val to: String,
    val content: String,
    val sim: Int?,
    val expiresAt: Long,
    val state: OutState,
    val error: String? = null,
    val attempt: Int = 0,
    val partsTotal: Int = 0,
    /** Proceso que hizo el último intento; si no es el actual, el envío se interrumpió. */
    val process: String? = null,
    val receivedAt: Long
)

@Entity(tableName = "part_results", primaryKeys = ["messageId", "attempt", "part", "kind"])
data class PartResult(val messageId: String, val attempt: Int, val part: Int, val kind: Kind, val code: Int, val at: Long)

@Entity(tableName = "inbound")
data class Inbound(
    @PrimaryKey val id: String,
    @ColumnInfo(name = "from_number") val from: String,
    val content: String,
    val sim: Int?,
    val at: Long
)

/** Mensaje hacia el servidor que espera su ack. Con [error], el servidor lo rechazó y no se reenvía. */
@Entity(tableName = "outbox")
data class OutboxItem(
    @PrimaryKey val key: String,
    val type: String,
    val payload: String,
    val createdAt: Long,
    val error: String? = null
)

@Dao
interface GatewayDao {
    @Insert(onConflict = OnConflictStrategy.IGNORE)
    suspend fun insert(m: Outgoing): Long

    @Insert(onConflict = OnConflictStrategy.IGNORE)
    suspend fun insert(m: Inbound): Long

    @Insert(onConflict = OnConflictStrategy.IGNORE)
    suspend fun insert(r: PartResult): Long

    @Insert(onConflict = OnConflictStrategy.IGNORE)
    suspend fun insert(o: OutboxItem): Long

    @Update
    suspend fun update(m: Outgoing)

    @Query("SELECT * FROM outgoing WHERE id = :id")
    suspend fun outgoing(id: String): Outgoing?

    @Query("SELECT * FROM outgoing WHERE state IN ('RECEIVED', 'SENDING') ORDER BY receivedAt, id")
    suspend fun open(): List<Outgoing>

    @Query("SELECT count(*) FROM outgoing WHERE state IN ('RECEIVED', 'SENDING')")
    fun watchOpen(): Flow<Int>

    @Query("SELECT * FROM part_results WHERE messageId = :id")
    suspend fun results(id: String): List<PartResult>

    @Query("SELECT * FROM outbox WHERE error IS NULL ORDER BY createdAt, rowid LIMIT 50")
    fun pending(): Flow<List<OutboxItem>>

    @Query("DELETE FROM outbox WHERE `key` = :key")
    suspend fun confirm(key: String)

    @Query("UPDATE outbox SET error = :error WHERE `key` = :key")
    suspend fun reject(key: String, error: String)

    @Query("SELECT * FROM outbox ORDER BY createdAt DESC LIMIT 200")
    fun outbox(): Flow<List<OutboxItem>>

    @Query("SELECT * FROM outgoing ORDER BY receivedAt DESC LIMIT 100")
    fun recentOutgoing(): Flow<List<Outgoing>>

    @Query("SELECT * FROM inbound ORDER BY at DESC LIMIT 100")
    fun recentInbound(): Flow<List<Inbound>>

    @Query(
        "DELETE FROM outgoing WHERE receivedAt < :before AND state IN ('SENT', 'DELIVERED', 'FAILED') " +
            "AND id NOT IN (SELECT substr(`key`, 8, 26) FROM outbox WHERE type = 'status')"
    )
    suspend fun purgeOutgoing(before: Long)

    @Query("DELETE FROM part_results WHERE messageId NOT IN (SELECT id FROM outgoing)")
    suspend fun purgeResults()

    @Query("DELETE FROM inbound WHERE at < :before AND 'inbound:' || id NOT IN (SELECT `key` FROM outbox)")
    suspend fun purgeInbound(before: Long)

    @Query("DELETE FROM outbox WHERE error IS NOT NULL AND createdAt < :before")
    suspend fun purgeRejected(before: Long)
}

@Database(entities = [Outgoing::class, PartResult::class, Inbound::class, OutboxItem::class], version = 1)
abstract class GatewayDb : RoomDatabase() {
    abstract fun dao(): GatewayDao
}
