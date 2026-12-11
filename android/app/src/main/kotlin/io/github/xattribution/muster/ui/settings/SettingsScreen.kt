package io.github.xattribution.muster.ui.settings

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import io.github.xattribution.muster.data.RoutePreference
import io.github.xattribution.muster.graph
import io.github.xattribution.muster.ui.Page
import io.github.xattribution.muster.ui.assets.Pill
import io.github.xattribution.muster.ui.assets.Segmented
import io.github.xattribution.muster.ui.assets.SheetButtons
import io.github.xattribution.muster.ui.change
import io.github.xattribution.muster.ui.common.Empty
import io.github.xattribution.muster.ui.common.Mono
import io.github.xattribution.muster.ui.common.Section
import io.github.xattribution.muster.ui.common.SectionRow
import io.github.xattribution.muster.ui.common.SectionTitle
import io.github.xattribution.muster.ui.common.Tag
import io.github.xattribution.muster.ui.common.TwoLine
import io.github.xattribution.muster.ui.common.Urgency
import io.github.xattribution.muster.ui.common.ago
import io.github.xattribution.muster.ui.rememberLoad
import io.github.xattribution.muster.ui.theme.SheetShape
import io.github.xattribution.muster.ui.theme.tokens
import kotlinx.coroutines.launch
import io.github.xattribution.muster.BuildConfig
import io.github.xattribution.muster.data.TetherState
import io.github.xattribution.muster.data.Updater
import androidx.compose.runtime.LaunchedEffect
import kotlinx.coroutines.delay

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SettingsScreen() {
    val g = LocalContext.current.graph
    val conn = g.connection
    val scope = rememberCoroutineScope()
    val paired by g.device.state.collectAsState()
    val links by g.tether.links.collectAsState()
    val update by g.updater.state.collectAsState()
    var tetherState by remember { mutableStateOf<TetherState?>(null) }
    var testResult by remember { mutableStateOf<String?>(null) }
    var testing by remember { mutableStateOf(false) }
    val bridgeId = paired?.info?.tether.orEmpty()
    LaunchedEffect(bridgeId, links, testing) {
        // tethersys has no "link changed" for the first connection on every
        // version, so look again every few seconds while this screen is up
        while (bridgeId.isNotEmpty()) {
            tetherState = g.tether.state(bridgeId)
            delay(4_000)
        }
    }
    var error by remember { mutableStateOf<String?>(null) }
    var unpairing by remember { mutableStateOf(false) }
    val load = rememberLoad("settings") { it.connections() }
    Page("Settings", load.refreshing, load::refresh, error = error) {
        item(key = "c-title") { SectionTitle("Connections") }
        item(key = "conns") {
            Section {
                val list = load.value
                if (list == null) Empty(load.error ?: "Loading")
                else if (list.isEmpty()) Empty("No systems connected yet.")
                list?.forEachIndexed { i, c ->
                    SectionRow(first = i == 0) {
                        TwoLine(c.name, if (c.lastError.isNotBlank()) c.lastError else "${c.target}, checked ${ago(c.lastRun)}", if (c.lastError.isNotBlank()) tokens.bad else null)
                        Pill("Run") { scope.launch { change(conn, { error = it }, { it.runConnection(c.name) }, load::refresh) } }
                    }
                }
            }
        }
        item(key = "p-title") { SectionTitle("This phone") }
        item(key = "phone") {
            val p = paired
            Section {
                SectionRow(first = true) {
                    TwoLine(p?.info?.deviceName ?: "Phone", "Muster ${p?.info?.version.orEmpty()}")
                }
                Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text("Reach Muster by", style = MaterialTheme.typography.bodySmall, color = tokens.ink3)
                    Segmented(listOf("AUTO", "HOME", "AWAY"), p?.preference?.name ?: "AUTO", { mapOf("AUTO" to "Best", "HOME" to "Home only", "AWAY" to "Away only")[it]!! }) {
                        g.device.setPreference(RoutePreference.valueOf(it))
                        conn.routes.let { _ -> }
                    }
                }
                p?.home?.let { SectionRow(first = false) { TwoLine("Home address", null); Mono(it) } }
                val bridge = p?.info?.tether.orEmpty()
                SectionRow(first = false) {
                    TwoLine("Reach from anywhere", testResult)
                    when {
                        bridge.isEmpty() -> Tag("Off in Muster", Urgency.OPEN)
                        !g.tether.usable -> Tag("Not on this phone", Urgency.OPEN)
                        else -> {
                            when (tetherState) {
                                TetherState.DIRECT -> Tag("Direct", Urgency.OK)
                                TetherState.RELAYED -> Tag("Relayed", Urgency.OK)
                                TetherState.JOINED -> Tag("Joined", Urgency.OK)
                                TetherState.NOT_JOINED -> Tag("Not joined", Urgency.OPEN)
                                else -> Tag("Starting", Urgency.OPEN)
                            }
                            Pill(if (testing) "Testing" else "Test") {
                                if (!testing) scope.launch {
                                    testing = true
                                    testResult = try {
                                        conn.testTether().let { "Works through the bridge: ${it.requestMs} ms a request, ${it.firstMs} ms to connect" }
                                    } catch (e: Exception) {
                                        if (e is kotlinx.coroutines.CancellationException) throw e
                                        e.message ?: "Didn't work"
                                    }
                                    testing = false
                                }
                            }
                        }
                    }
                }
                SectionRow(first = false) {
                    TwoLine("App ${BuildConfig.VERSION_NAME}", when (val u = update) {
                        Updater.State.Idle -> null
                        Updater.State.Checking -> "Checking Muster"
                        Updater.State.Current -> "Up to date"
                        is Updater.State.Downloading -> "Downloading ${u.release.version}, ${(u.done * 100 / u.release.size.coerceAtLeast(1))}%"
                        is Updater.State.Installing -> "Installing ${u.release.version}"
                        is Updater.State.Failed -> u.message
                    }, if (update is Updater.State.Failed) tokens.bad else null)
                    Pill("Check") { g.updater.check() }
                }
                SectionRow(first = false, onClick = { unpairing = true }) {
                    Text("Remove this phone", color = tokens.bad, style = MaterialTheme.typography.bodyLarge)
                }
            }
        }
    }
    if (unpairing) {
        ModalBottomSheet(onDismissRequest = { unpairing = false }, sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true), shape = SheetShape, containerColor = tokens.pane) {
            Column(Modifier.padding(horizontal = 20.dp).padding(bottom = 16.dp).navigationBarsPadding(), verticalArrangement = Arrangement.spacedBy(12.dp)) {
                Text("Remove this phone?", style = MaterialTheme.typography.headlineSmall)
                Text("It forgets its keys and Muster forgets it. You can pair it again from Settings on the web.", style = MaterialTheme.typography.bodyMedium, color = tokens.ink2)
                SheetButtons("Remove", enabled = true, onCancel = { unpairing = false }, destructive = true) {
                    unpairing = false
                    scope.launch { conn.unpair() }
                }
            }
        }
    }
}
