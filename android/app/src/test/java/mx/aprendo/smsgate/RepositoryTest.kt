package mx.aprendo.smsgate

import android.app.Application
import androidx.room.Room
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import mx.aprendo.smsgate.data.GatewayDb
import mx.aprendo.smsgate.data.Kind
import mx.aprendo.smsgate.data.OutState
import mx.aprendo.smsgate.data.Repository
import mx.aprendo.smsgate.protocol.SendMessage
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.Config

private const val ID = "01JERZ6Q8W3N5T7V9X1Y2Z3A4B"

@RunWith(RobolectricTestRunner::class)
@Config(sdk = [34], application = Application::class)
class RepositoryTest {
    private val db = Room.inMemoryDatabaseBuilder(RuntimeEnvironment.getApplication(), GatewayDb::class.java)
        .allowMainThreadQueries().build()
    private var clock = 1_000_000L
    private val repo = Repository(db) { clock }
    private val send = SendMessage(1, ID, "+525512345678", "hola", null, "2030-01-01T00:00:00Z")

    @After
    fun close() = db.close()

    private suspend fun keys() = repo.dao.pending().first().map { it.key }

    @Test
    fun `un SMS recibido dos veces se guarda y reporta una vez`() = runBlocking {
        assertTrue(repo.addInbound("+52", "OK", 1, 5_000))
        assertFalse(repo.addInbound("+52", "OK", 1, 5_000))
        assertTrue(repo.addInbound("+52", "OK", 1, 6_000))
        assertTrue(repo.addInbound("+52", "OK", 2, 5_000))
        assertEquals(3, keys().size)
        assertEquals(3, repo.dao.recentInbound().first().size)
        keys().forEach { repo.dao.confirm(it) }
        assertFalse("tampoco después de confirmarlo", repo.addInbound("+52", "OK", 1, 5_000))
        assertTrue(keys().isEmpty())
    }

    @Test
    fun `un send repetido no se vuelve a enviar y repite su ultimo estado`() = runBlocking {
        repo.accept(send)
        repo.accept(send)
        assertEquals(1, repo.dao.open().size)
        assertTrue(keys().isEmpty())
        assertEquals(1, repo.startAttempt(ID, 1, "p"))
        repo.addResult(ID, 1, 0, Kind.SENT, -1)
        assertEquals(listOf("status:$ID:sent"), keys())
        repo.dao.confirm("status:$ID:sent")
        repo.accept(send)
        assertEquals(listOf("status:$ID:sent"), keys())
        assertTrue(repo.dao.open().isEmpty())
    }

    @Test
    fun `los estados no retroceden ni se duplican`() = runBlocking {
        repo.accept(send)
        repo.startAttempt(ID, 1, "p")
        repo.addResult(ID, 1, 0, Kind.DELIVERED, 0)
        repo.addResult(ID, 1, 0, Kind.DELIVERED, 0)
        repo.addResult(ID, 1, 0, Kind.SENT, -1)
        repo.fail(ID, "x")
        assertEquals(OutState.DELIVERED, repo.dao.outgoing(ID)?.state)
        assertEquals(listOf("status:$ID:delivered"), keys())
    }

    @Test
    fun `los SMS de prueba no se reportan al servidor`() = runBlocking {
        repo.addLocal("+52", "x")
        repo.fail(repo.dao.open().single().id, "sim_unavailable")
        assertTrue(keys().isEmpty())
    }

    @Test
    fun `la limpieza conserva lo no confirmado`() = runBlocking {
        repo.accept(send)
        repo.startAttempt(ID, 1, "p")
        repo.addResult(ID, 1, 0, Kind.SENT, -1)
        repo.addInbound("+52", "OK", 1, clock)
        clock += 31L * 24 * 3_600_000
        repo.purge()
        assertEquals(OutState.SENT, repo.dao.outgoing(ID)?.state)
        assertEquals(1, repo.dao.recentInbound().first().size)
        keys().forEach { repo.dao.confirm(it) }
        repo.purge()
        assertEquals(null, repo.dao.outgoing(ID))
        assertTrue(repo.dao.recentInbound().first().isEmpty())
    }
}
