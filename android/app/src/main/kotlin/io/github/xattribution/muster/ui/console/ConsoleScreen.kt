package io.github.xattribution.muster.ui.console

import android.annotation.SuppressLint
import android.webkit.JavascriptInterface
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.ui.draw.clip
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import io.github.xattribution.muster.core.ConsoleOpened
import io.github.xattribution.muster.graph
import io.github.xattribution.muster.ui.assets.Pill
import io.github.xattribution.muster.ui.common.friendly
import io.github.xattribution.muster.ui.theme.tokens
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private sealed interface Out {
    data class Input(val b64: String) : Out
    data class Size(val cols: Int, val rows: Int) : Out
}

/**
 * A terminal on a host, over the same encrypted channel as everything else in the
 * app (at home or through the bridge). Muster opens the shell with a five-minute
 * certificate; this window takes control, polls for output and sends keys in order.
 * A web window on the same host joins the same shell.
 */
@SuppressLint("SetJavaScriptEnabled")
@Composable
fun ConsoleScreen(asset: String, onClose: () -> Unit) {
    val g = LocalContext.current.graph
    val conn = g.connection
    val t = tokens
    val scope = rememberCoroutineScope()
    var status by remember { mutableStateOf("Connecting to $asset") }
    var opened by remember { mutableStateOf<ConsoleOpened?>(null) }
    var ctrl by remember { mutableStateOf(false) }
    var web by remember { mutableStateOf<WebView?>(null) }
    val outbox = remember { Channel<Out>(Channel.UNLIMITED) }
    BackHandler(onBack = onClose)

    fun js(code: String) = web?.post { web?.evaluateJavascript(code, null) }

    LaunchedEffect(asset) {
        val o = try {
            conn.use { it.consoleOpen(asset) }
        } catch (e: Exception) {
            if (e is CancellationException) throw e
            status = friendly(e)
            return@LaunchedEffect
        }
        opened = o
        status = "Terminal on $asset as ${o.account}"
        // keys and resizes go out one at a time, in the order they were typed
        launch {
            for (m in outbox) {
                runCatching {
                    conn.use { api ->
                        when (m) {
                            is Out.Input -> api.consoleWrite(o.session, o.viewer, m.b64)
                            is Out.Size -> api.consoleResize(o.session, o.viewer, m.cols, m.rows)
                        }
                    }
                }
            }
        }
        var since = -1L
        while (isActive) {
            val r = try {
                conn.use { it.consoleRead(o.session, o.viewer, since) }
            } catch (e: Exception) {
                if (e is CancellationException) throw e
                status = friendly(e)
                if (e.message.orEmpty().contains("no longer attached") || e.message.orEmpty().contains("has ended")) break
                delay(1500)
                continue
            }
            if (r.reset) js("reset()")
            r.data?.takeIf { it.isNotEmpty() }?.let { js("w('$it')") }
            since = r.next
            if (r.closed) {
                status = r.why.ifBlank { "The session ended." }
                break
            }
            status = if (r.role == "control") "Terminal on $asset as ${o.account}" else "Watching $asset"
        }
    }
    DisposableEffect(asset) {
        onDispose {
            outbox.close()
            opened?.let { o -> scope.launch(NonCancellable + Dispatchers.IO) { runCatching { conn.use { it.consoleDetach(o.session, o.viewer) } } } }
        }
    }

    Column(Modifier.fillMaxSize().background(t.page).safeDrawingPadding().imePadding()) {
        Row(Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 8.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Pill("Close", onClose)
            Text(status, style = MaterialTheme.typography.bodySmall, color = t.ink2, modifier = Modifier.weight(1f), maxLines = 2)
            opened?.let { o ->
                Text("End", style = MaterialTheme.typography.labelLarge, color = t.bad,
                    modifier = Modifier.clip(RoundedCornerShape(50)).background(t.fill)
                        .clickable { scope.launch { runCatching { conn.use { it.consoleEnd(o.session) } }; onClose() } }
                        .padding(horizontal = 14.dp, vertical = 6.dp))
            }
        }
        Row(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(horizontal = 12.dp).padding(bottom = 8.dp), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            val keys = listOf("Esc" to "\u001b", "Tab" to "\t", "↑" to "\u001b[A", "↓" to "\u001b[B", "←" to "\u001b[D", "→" to "\u001b[C", "|" to "|", "~" to "~", "/" to "/", "-" to "-")
            KeyCap("Ctrl", on = ctrl) { ctrl = !ctrl; js("setCtrl($ctrl)") }
            keys.forEach { (label, seq) -> KeyCap(label) { js("key(${jsString(seq)})") } }
        }
        Box(Modifier.weight(1f).fillMaxWidth()) {
            AndroidView(modifier = Modifier.fillMaxSize(), factory = { ctx ->
                WebView(ctx).apply {
                    settings.javaScriptEnabled = true
                    settings.allowFileAccess = true
                    setBackgroundColor(t.pane.toArgb())
                    webViewClient = WebViewClient()
                    addJavascriptInterface(object {
                        @JavascriptInterface fun input(b64: String) { outbox.trySend(Out.Input(b64)) }
                        @JavascriptInterface fun resize(cols: Int, rows: Int) { outbox.trySend(Out.Size(cols, rows)) }
                        @JavascriptInterface fun ctrlUsed() { ctrl = false }
                    }, "Muster")
                    val hex = { c: Color -> "%06x".format(c.toArgb() and 0xFFFFFF) }
                    loadUrl("file:///android_asset/console/index.html?bg=${hex(t.pane)}&fg=${hex(t.ink)}&sel=${hex(t.rule)}&fs=13")
                    web = this
                }
            })
        }
    }
}

private fun jsString(s: String) = "'" + s.flatMap { c -> if (c.code < 32 || c == '\'' || c == '\\') "\\u%04x".format(c.code).toList() else listOf(c) }.joinToString("") + "'"

@Composable
private fun KeyCap(label: String, on: Boolean = false, onClick: () -> Unit) {
    val t = tokens
    Text(label, style = MaterialTheme.typography.labelLarge, color = if (on) t.onAccent else t.ink,
        modifier = Modifier.clip(RoundedCornerShape(8.dp)).background(if (on) t.accent else t.fill).clickable(onClick = onClick).padding(horizontal = 14.dp, vertical = 8.dp))
}
