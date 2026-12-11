package io.github.xattribution.muster.ui.glance

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import io.github.xattribution.muster.core.GlanceHost
import io.github.xattribution.muster.ui.Page
import io.github.xattribution.muster.ui.common.Busy
import io.github.xattribution.muster.ui.common.Empty
import io.github.xattribution.muster.ui.common.Meter
import io.github.xattribution.muster.ui.common.Mono
import io.github.xattribution.muster.ui.common.Section
import io.github.xattribution.muster.ui.common.SectionRow
import io.github.xattribution.muster.ui.common.SectionTitle
import io.github.xattribution.muster.ui.common.TwoLine
import io.github.xattribution.muster.ui.rememberLoad
import io.github.xattribution.muster.ui.theme.tokens
import kotlin.math.roundToInt

@Composable
fun GlanceScreen(onAsset: (String) -> Unit) {
    val load = rememberLoad("glance", everyMs = 30_000) { it.glance() }
    val g = load.value
    Page("Glance", load.refreshing, load::refresh, error = load.error.takeIf { g == null }) {
        if (g == null) {
            item { if (load.error == null) Busy() }
            return@Page
        }
        item(key = "hosts") {
            Section {
                if (g.hosts.isEmpty()) Empty("Nothing reporting yet.")
                g.hosts.forEachIndexed { i, h -> HostRow(h, first = i == 0) { onAsset(h.asset) } }
            }
        }
        if (g.sessions.isNotEmpty()) {
            item(key = "sessions-title") { SectionTitle("Signed in now") }
            item(key = "sessions") {
                Section {
                    g.sessions.forEachIndexed { i, s ->
                        SectionRow(first = i == 0) { TwoLine("${s.user} on ${s.asset}", listOfNotNull(s.from.ifBlank { null }?.let { "from $it" }, "since ${s.since}").joinToString(", ")) }
                    }
                }
            }
        }
        if (g.failedServices.isNotEmpty()) {
            item(key = "failed-title") { SectionTitle("Failed services") }
            item(key = "failed") {
                Section {
                    g.failedServices.forEachIndexed { i, f ->
                        SectionRow(first = i == 0, onClick = { onAsset(f.asset) }) {
                            Column(Modifier.weight(1f)) { Mono(f.unit, tokens.bad) }
                            Text(f.asset, style = MaterialTheme.typography.bodySmall, color = tokens.ink3)
                        }
                    }
                }
            }
        }
        if (g.served.isNotEmpty()) {
            item(key = "served-title") { SectionTitle("Served on the network") }
            item(key = "served") {
                Section {
                    g.served.entries.forEachIndexed { i, (asset, ports) ->
                        SectionRow(first = i == 0, onClick = { onAsset(asset) }) {
                            TwoLine(asset, ports.joinToString(" · "))
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun HostRow(h: GlanceHost, first: Boolean, onClick: () -> Unit) {
    val t = tokens
    if (!first) HorizontalDivider(Modifier.padding(start = 16.dp), color = t.rule)
    Column(Modifier.fillMaxWidth().clickable(onClick = onClick).padding(horizontal = 16.dp, vertical = 12.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(h.asset, style = MaterialTheme.typography.bodyLarge.copy(fontWeight = FontWeight.SemiBold), modifier = Modifier.weight(1f))
            val note = when {
                h.state == "silent" -> "Not answering" to t.bad
                h.failedServices > 0 -> "${h.failedServices} failed" to t.bad
                h.containersRunning.isNotBlank() -> "${h.containersRunning} containers" to t.ink3
                h.uptime.isNotBlank() -> "up ${h.uptime}" to t.ink3
                else -> null
            }
            note?.let { (text, c) -> Text(text, style = MaterialTheme.typography.bodySmall, color = c) }
        }
        Metric("CPU", h.cpuPct, h.cpuPct?.let { "${it.roundToInt()}%" })
        Metric("Memory", h.memoryPct, h.memory.ifBlank { h.memoryPct?.let { "${it.roundToInt()}%" } })
        Metric("Disk", h.fullestDiskPct, h.fullestDiskPct?.let { "${it.roundToInt()}% ${h.fullestDisk}" })
        if (h.gpu.isNotBlank()) Text("GPU ${h.gpu}", style = MaterialTheme.typography.bodySmall, color = t.ink3)
    }
}

@Composable
private fun Metric(label: String, pct: Double?, text: String?) {
    Row(verticalAlignment = Alignment.CenterVertically) {
        Text(label, style = MaterialTheme.typography.bodySmall, color = tokens.ink3, modifier = Modifier.width(64.dp))
        Meter(pct, text.orEmpty())
    }
}
