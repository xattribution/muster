package io.github.xattribution.muster.ui

import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.MutableState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalContext
import io.github.xattribution.muster.core.MusterApi
import io.github.xattribution.muster.graph
import io.github.xattribution.muster.ui.common.friendly
import kotlinx.coroutines.delay
import kotlin.coroutines.cancellation.CancellationException

/** Data loaded from Muster, refreshed on demand and every [everyMs] while on screen. */
class Load<T>(private val data: MutableState<T?>, private val err: MutableState<String?>, private val busy: MutableState<Boolean>, private val bump: () -> Unit) {
    val value: T? get() = data.value
    val error: String? get() = err.value
    val refreshing: Boolean get() = busy.value
    fun refresh() = bump()
}

@Composable
fun <T> rememberLoad(vararg keys: Any?, everyMs: Long = 60_000, load: suspend (MusterApi) -> T): Load<T> {
    val conn = LocalContext.current.graph.connection
    val data = remember(*keys) { mutableStateOf<T?>(null) }
    val err = remember(*keys) { mutableStateOf<String?>(null) }
    val busy = remember(*keys) { mutableStateOf(false) }
    var tick by remember(*keys) { mutableIntStateOf(0) }
    LaunchedEffect(tick, *keys) {
        while (true) {
            busy.value = true
            try {
                data.value = conn.use(load)
                err.value = null
            } catch (e: Exception) {
                if (e is CancellationException) throw e
                err.value = friendly(e)
            } finally {
                busy.value = false
            }
            delay(everyMs)
        }
    }
    return remember(*keys) { Load(data, err, busy) { tick++ } }
}

/** Runs one change against Muster, then [after] (usually a refresh). Errors go to [onError]. */
suspend fun change(conn: io.github.xattribution.muster.data.Connection, onError: (String) -> Unit, block: suspend (MusterApi) -> Unit, after: () -> Unit) {
    try {
        conn.use(block)
        after()
    } catch (e: Exception) {
        if (e is CancellationException) throw e
        onError(friendly(e))
    }
}
