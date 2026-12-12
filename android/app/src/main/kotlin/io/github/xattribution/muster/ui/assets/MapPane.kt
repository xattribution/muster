package io.github.xattribution.muster.ui.assets

import android.annotation.SuppressLint
import android.webkit.JavascriptInterface
import android.webkit.WebView
import android.webkit.WebViewClient
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import io.github.xattribution.muster.core.Socket
import io.github.xattribution.muster.ui.common.Busy
import io.github.xattribution.muster.ui.linkLine
import io.github.xattribution.muster.ui.rememberLoad
import io.github.xattribution.muster.ui.theme.tokens
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

/** The map: the web's own drawing in a WebView, fed by the map and network tools. */
@SuppressLint("SetJavaScriptEnabled")
@Composable
fun MapPane(toggle: @Composable () -> Unit, onOpen: (String) -> Unit) {
    val t = tokens
    val load = rememberLoad("map", everyMs = 120_000) { api ->
        coroutineScope {
            val m = async { api.map() }
            val n = async { api.network() }
            JsonObject(m.await() + ("sockets" to Json.encodeToJsonElement(ListSerializer(Socket.serializer()), n.await())))
        }
    }
    var web by remember { mutableStateOf<WebView?>(null) }
    var ready by remember { mutableStateOf(false) }
    val openNow by rememberUpdatedState(onOpen)
    val hex = { c: Color -> "#%06x".format(c.toArgb() and 0xFFFFFF) }
    val vars = buildJsonObject {
        put("--bg", hex(t.page)); put("--pane", hex(t.pane)); put("--fill", hex(t.fill)); put("--thumb", hex(t.thumb))
        put("--rule", hex(t.rule)); put("--ink", hex(t.ink)); put("--ink-2", hex(t.ink2)); put("--ink-3", hex(t.ink3))
        put("--link", hex(t.link)); put("--accent", hex(t.accent)); put("--bad", hex(t.bad)); put("--unk", hex(t.unk))
    }
    val graph = load.value
    LaunchedEffect(graph, ready, vars) {
        if (graph != null && ready) web?.evaluateJavascript("show($graph, $vars)", null)
    }
    val insets = WindowInsets.safeDrawing.asPaddingValues()
    val (line, bad) = linkLine()
    Column(Modifier.fillMaxSize().padding(top = insets.calculateTopPadding() + 24.dp)) {
        Column(Modifier.padding(horizontal = 16.dp)) {
            Text("Assets", style = MaterialTheme.typography.headlineLarge, modifier = Modifier.padding(start = 4.dp))
            Text(load.error ?: line, style = MaterialTheme.typography.bodySmall, color = if (load.error != null || bad) t.bad else t.ink3,
                modifier = Modifier.padding(start = 4.dp, top = 2.dp, bottom = 16.dp))
            toggle()
        }
        Box(Modifier.weight(1f).fillMaxWidth().padding(top = 8.dp, start = 12.dp, end = 12.dp)) {
            AndroidView(modifier = Modifier.fillMaxSize(), factory = { ctx ->
                WebView(ctx).apply {
                    settings.javaScriptEnabled = true
                    settings.allowFileAccess = true
                    settings.builtInZoomControls = true
                    settings.displayZoomControls = false
                    setBackgroundColor(t.page.toArgb())
                    webViewClient = object : WebViewClient() {
                        override fun onPageFinished(view: WebView?, url: String?) { ready = true }
                    }
                    addJavascriptInterface(object {
                        @JavascriptInterface fun open(name: String) { post { openNow(name) } }
                    }, "Muster")
                    loadUrl("file:///android_asset/map/index.html")
                    web = this
                }
            })
            if (graph == null && load.error == null) Busy()
        }
    }
}
