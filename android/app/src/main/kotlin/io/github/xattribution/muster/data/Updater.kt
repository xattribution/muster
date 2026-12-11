package io.github.xattribution.muster.data

import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageInstaller
import android.os.Build
import android.util.Log
import io.github.xattribution.muster.BuildConfig
import io.github.xattribution.muster.core.AppRelease
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import okio.HashingSink
import okio.buffer
import okio.sink
import java.io.File
import java.util.concurrent.atomic.AtomicBoolean
import kotlin.coroutines.cancellation.CancellationException

/**
 * Keeps the app current from the Muster it is paired with. On launch, and when
 * asked, it checks what Muster serves; a newer build is downloaded through the
 * channel (so it works away from home too), checked against Muster's SHA-256,
 * and handed to Android's installer. Android shows its own confirm the first
 * time; once Muster installed itself, Android 12 and later update it quietly.
 */
class Updater(private val context: Context, private val connection: Connection) {
    sealed interface State {
        data object Idle : State
        data object Checking : State
        data object Current : State
        data class Downloading(val release: AppRelease, val done: Long) : State
        data class Installing(val release: AppRelease) : State
        data class Failed(val message: String) : State
    }

    private val _state = MutableStateFlow<State>(State.Idle)
    val state: StateFlow<State> = _state
    private val busy = AtomicBoolean(false)
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    /** Checks and, when Muster has a newer build, installs it. */
    fun check() {
        if (!busy.compareAndSet(false, true)) return
        scope.launch {
            try {
                _state.value = State.Checking
                val rel = connection.use { it.appLatest() }
                if (rel == null || rel.code <= BuildConfig.VERSION_CODE) {
                    _state.value = State.Current
                    return@launch
                }
                val file = download(rel)
                _state.value = State.Installing(rel)
                install(file)
            } catch (e: Exception) {
                if (e is CancellationException) throw e
                Log.w(TAG, "update failed: ${e.javaClass.simpleName}: ${e.message}")
                _state.value = State.Failed(e.message ?: "Update failed")
            } finally {
                busy.set(false)
            }
        }
    }

    private suspend fun download(rel: AppRelease): File = withContext(Dispatchers.IO) {
        val dir = context.cacheDir.resolve("update").apply { mkdirs() }
        dir.listFiles()?.forEach { it.delete() }
        val file = dir.resolve("muster-${rel.code}.apk")
        _state.value = State.Downloading(rel, 0)
        val hashing = HashingSink.sha256(file.sink())
        hashing.buffer().use { out ->
            connection.use { api -> api.downloadApp(out) { _state.value = State.Downloading(rel, it) } }
        }
        val got = hashing.hash.hex()
        if (file.length() != rel.size || !got.equals(rel.sha256, ignoreCase = true)) {
            file.delete()
            throw IllegalStateException("The download didn't match what Muster published")
        }
        file
    }

    private fun install(file: File) {
        val pi = context.packageManager.packageInstaller
        val params = PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL).apply {
            setAppPackageName(context.packageName)
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) setRequireUserAction(PackageInstaller.SessionParams.USER_ACTION_NOT_REQUIRED)
        }
        val id = pi.createSession(params)
        pi.openSession(id).use { s ->
            s.openWrite("muster.apk", 0, file.length()).use { out ->
                file.inputStream().use { it.copyTo(out) }
                s.fsync(out)
            }
            val intent = Intent(context, InstallResult::class.java).setPackage(context.packageName)
            val flags = PendingIntent.FLAG_UPDATE_CURRENT or (if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) PendingIntent.FLAG_MUTABLE else 0)
            s.commit(PendingIntent.getBroadcast(context, id, intent, flags).intentSender)
        }
    }

    companion object {
        const val TAG = "MusterUpdate"
    }
}

/** Android's answer to an install: asks the person when Android needs a confirm. */
class InstallResult : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        when (intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE)) {
            PackageInstaller.STATUS_PENDING_USER_ACTION -> {
                @Suppress("DEPRECATION")
                val confirm = if (Build.VERSION.SDK_INT >= 33) intent.getParcelableExtra(Intent.EXTRA_INTENT, Intent::class.java) else intent.getParcelableExtra(Intent.EXTRA_INTENT)
                confirm?.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)?.let(context::startActivity)
            }
            PackageInstaller.STATUS_SUCCESS -> Unit
            else -> Log.w(Updater.TAG, "install: ${intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE)}")
        }
    }
}
