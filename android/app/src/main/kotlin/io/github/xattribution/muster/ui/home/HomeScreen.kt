package io.github.xattribution.muster.ui.home

import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import io.github.xattribution.muster.core.Dashboard
import io.github.xattribution.muster.graph
import io.github.xattribution.muster.ui.Dest
import io.github.xattribution.muster.ui.common.Meter
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.RowScope
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalContext
import kotlinx.coroutines.launch
import io.github.xattribution.muster.core.Posture
import io.github.xattribution.muster.ui.Page
import io.github.xattribution.muster.ui.common.Section
import io.github.xattribution.muster.ui.common.SectionRow
import io.github.xattribution.muster.ui.common.SectionTitle
import io.github.xattribution.muster.ui.common.Tag
import io.github.xattribution.muster.ui.common.TwoLine
import io.github.xattribution.muster.ui.common.Urgency
import io.github.xattribution.muster.ui.common.clock
import io.github.xattribution.muster.ui.common.day
import io.github.xattribution.muster.ui.common.dueOf
import io.github.xattribution.muster.ui.common.Busy
import io.github.xattribution.muster.ui.rememberLoad
import io.github.xattribution.muster.ui.theme.tokens
import kotlin.math.roundToInt

private data class Home(val d: Dashboard, val posture: Posture)

@Composable
fun HomeScreen(onAsset: (String) -> Unit, onGo: (Dest) -> Unit) {
    val load = rememberLoad("home", everyMs = 60_000) { api -> coroutineScope { val d = async { api.dashboard() }; val p = async { api.posture() }; Home(d.await(), p.await()) } }
    var sheet by remember { mutableStateOf<String?>(null) }
    val h = load.value
    Page("Overview", load.refreshing, load::refresh, error = load.error.takeIf { h == null }) {
        if (h == null) {
            item { if (load.error == null) Busy() }
            return@Page
        }
        val d = h.d
        item(key = "posture") { PostureCard(d) }
        item(key = "tiles") {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Tile("${d.open}", "Open findings",
                        listOf(d.overdue.takeIf { it > 0 }?.let { "$it overdue" }, d.dueSoon.takeIf { it > 0 }?.let { "$it due in 3 days" }).filterNotNull().joinToString(", ").ifBlank { "None overdue" },
                        subColor = if (d.overdue > 0) tokens.bad else null) { sheet = "findings" }
                    val pkgs = d.securityUpdates + d.otherUpdates
                    Tile("${pkgs + d.imageUpdates}", "Updates waiting",
                        listOfNotNull("${d.securityUpdates} security", "${d.otherUpdates} other", d.imageUpdates.takeIf { it > 0 }?.let { "$it images" }).joinToString(", "),
                        subColor = if (d.securityUpdates > 0) tokens.soon else null) { onGo(Dest.UPDATES) }
                }
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Tile("${d.containersRunning}", "Containers running", "of ${d.containers} on ${d.hosts} ${if (d.hosts == 1) "host" else "hosts"}",
                        subColor = if (d.containersRunning < d.containers) tokens.soon else null) { sheet = "containers" }
                    Tile("${d.review}", "To review", if (d.flagged > 0) "${d.flagged} flagged" else "Nothing flagged") { onGo(Dest.REVIEW) }
                }
            }
        }
        if (d.failingSources.isNotEmpty()) item(key = "failing") {
            Section {
                SectionRow(first = true, onClick = { onGo(Dest.SETTINGS) }) {
                    TwoLine("${d.failingSources.size} of ${d.sources} sources failing", d.failingSources.joinToString(", "), tokens.bad)
                }
            }
        }
        val needs = h.posture.assets.filter { it.state == "out" || it.state == "partial" || it.state == "silent" }
        if (needs.isNotEmpty()) {
            item(key = "needs-title") { SectionTitle("Needs you") }
            item(key = "needs") {
                Section {
                    needs.forEachIndexed { i, a ->
                        SectionRow(first = i == 0, onClick = { onAsset(a.name) }) {
                            TwoLine(a.name, a.why.ifBlank { a.label })
                            val (text, u) = io.github.xattribution.muster.ui.assets.stateTag(a)
                            Tag(text, u)
                        }
                    }
                }
            }
        }
        if (d.busiest.isNotEmpty()) {
            item(key = "busy-title") { SectionTitle("Busiest") }
            item(key = "busy") {
                Section {
                    d.busiest.forEachIndexed { i, b ->
                        val (label, pct) = when (b.top) { "memory" -> "Memory" to b.memory; "disk" -> "Disk" to b.disk; else -> "CPU" to b.cpu }
                        SectionRow(first = i == 0, onClick = { onAsset(b.asset) }) {
                            TwoLine(b.asset, label)
                            Meter(pct, "${pct.roundToInt()}%", width = 96.dp)
                        }
                    }
                }
            }
        }
        item(key = "coming-title") { SectionTitle("Coming up") }
        item(key = "coming") {
            Section {
                if (d.comingUp.isEmpty()) io.github.xattribution.muster.ui.common.Empty("Nothing due.")
                d.comingUp.forEachIndexed { i, f ->
                    SectionRow(first = i == 0, onClick = { onAsset(f.asset) }) {
                        TwoLine(f.asset, f.title)
                        val due = dueOf(f.due, f.overdue)
                        Tag(due.text, due.urgency)
                    }
                }
            }
        }
    }
    when (sheet) {
        "findings" -> FindingsSheet(onDismiss = { sheet = null }) { sheet = null; onAsset(it) }
        "containers" -> ContainersSheet(onDismiss = { sheet = null }) { sheet = null; onAsset(it) }
    }
}

/** A number with what it counts and one line of context; tapping goes where it's handled. */
@Composable
private fun RowScope.Tile(value: String, label: String, sub: String, subColor: androidx.compose.ui.graphics.Color? = null, onClick: () -> Unit) {
    val t = tokens
    Column(
        Modifier.weight(1f).clip(RoundedCornerShape(16.dp)).background(t.pane).clickable(onClick = onClick).padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(2.dp),
    ) {
        Text(value, style = MaterialTheme.typography.headlineLarge.copy(fontFeatureSettings = "tnum"))
        Text(label, style = MaterialTheme.typography.bodyMedium, color = t.ink)
        Text(sub, style = MaterialTheme.typography.bodySmall, color = subColor ?: t.ink3, maxLines = 2)
    }
}

@Composable
private fun PostureCard(p: Dashboard) {
    val t = tokens
    Section {
        Column(Modifier.padding(20.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Row(verticalAlignment = Alignment.Bottom) {
                Text("${p.posture.roundToInt()}%", style = MaterialTheme.typography.displayLarge)
                Text("in policy", style = MaterialTheme.typography.bodyLarge, color = t.ink2, modifier = Modifier.padding(start = 8.dp, bottom = 10.dp))
                Spacer(Modifier.weight(1f))
                Column(horizontalAlignment = Alignment.End, modifier = Modifier.padding(bottom = 8.dp)) {
                    Text("Next muster", style = MaterialTheme.typography.bodySmall, color = t.ink3)
                    Text("${day(p.nextMuster).substringBefore(' ')} ${clock(p.nextMuster)}", style = MaterialTheme.typography.bodySmall, color = t.ink2)
                }
            }
            // in policy, out, no answer: one stacked bar, each segment its status color
            val total = (p.inPolicy + p.outOfPolicy + p.notAnswering).coerceAtLeast(1)
            Row(
                Modifier.fillMaxWidth().height(8.dp).semantics { contentDescription = "${p.inPolicy} in policy, ${p.outOfPolicy} out, ${p.notAnswering} not answering" },
                horizontalArrangement = Arrangement.spacedBy(3.dp),
            ) {
                listOf(p.inPolicy to t.ok, p.outOfPolicy to t.bad, p.notAnswering to t.unk).filter { it.first > 0 }.forEach { (n, c) ->
                    Box(Modifier.weight(n.toFloat() / total).fillMaxHeight().clip(RoundedCornerShape(4.dp)).background(c))
                }
            }
            Row(horizontalArrangement = Arrangement.spacedBy(16.dp)) {
                Legend("${p.inPolicy} in policy", t.ok)
                Legend("${p.outOfPolicy} out", t.bad)
                Legend("${p.notAnswering} not answering", t.unk)
            }
            if (p.musters.size >= 2) Trend(p.musters.map { it.posture })
        }
    }
}

@Composable
private fun Legend(text: String, color: androidx.compose.ui.graphics.Color) {
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
        Box(Modifier.width(8.dp).height(8.dp).clip(RoundedCornerShape(4.dp)).background(color))
        Text(text, style = MaterialTheme.typography.bodySmall, color = tokens.ink2)
    }
}

/** The last 30 daily musters as a line on a gray well, no axes. */
@Composable
private fun Trend(vals: List<Double>) {
    val t = tokens
    val lo = minOf(vals.min(), 80.0)
    Box(Modifier.fillMaxWidth().height(56.dp).clip(RoundedCornerShape(12.dp)).background(t.fill).padding(horizontal = 12.dp, vertical = 10.dp)) {
        Canvas(Modifier.fillMaxWidth().fillMaxHeight().semantics { contentDescription = "Posture over the last ${vals.size} musters" }) {
            val step = size.width / (vals.size - 1)
            fun y(v: Double) = (size.height * (1 - (v - lo) / (100 - lo))).toFloat()
            for (i in 1 until vals.size) {
                drawLine(t.ink2, Offset(step * (i - 1), y(vals[i - 1])), Offset(step * i, y(vals[i])), strokeWidth = 2.dp.toPx(), cap = StrokeCap.Round)
            }
        }
    }
}

/** Open findings by due date, in place: what they are without leaving Home. */
@OptIn(androidx.compose.material3.ExperimentalMaterial3Api::class)
@Composable
private fun FindingsSheet(onDismiss: () -> Unit, onAsset: (String) -> Unit) {
    val load = rememberLoad("findings-sheet") { it.findings() }
    androidx.compose.material3.ModalBottomSheet(onDismissRequest = onDismiss, sheetState = androidx.compose.material3.rememberModalBottomSheetState(skipPartiallyExpanded = true),
        shape = io.github.xattribution.muster.ui.theme.SheetShape, containerColor = tokens.pane) {
        Column(Modifier.padding(horizontal = 20.dp).padding(bottom = 16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("Open findings", style = MaterialTheme.typography.headlineSmall)
            val list = load.value?.filter { it.closed.isBlank() }?.sortedWith(compareBy({ !it.overdue }, { it.due.ifBlank { "9" } }))
            if (list == null) Busy()
            else Column(Modifier.heightIn(max = 480.dp).verticalScroll(rememberScrollState())) {
                list.forEachIndexed { i, f ->
                    SectionRow(first = i == 0, onClick = { onAsset(f.asset) }) {
                        TwoLine(f.title, f.asset)
                        val d = dueOf(f.due, f.overdue)
                        if (f.due.isBlank()) Tag("Watching", Urgency.OPEN) else Tag(d.text, d.urgency)
                    }
                }
            }
        }
    }
}

/** Containers per host, in place: running of all, and which ones aren't. */
@OptIn(androidx.compose.material3.ExperimentalMaterial3Api::class)
@Composable
private fun ContainersSheet(onDismiss: () -> Unit, onAsset: (String) -> Unit) {
    val load = rememberLoad("containers-sheet") { it.glance() }
    androidx.compose.material3.ModalBottomSheet(onDismissRequest = onDismiss, sheetState = androidx.compose.material3.rememberModalBottomSheetState(skipPartiallyExpanded = true),
        shape = io.github.xattribution.muster.ui.theme.SheetShape, containerColor = tokens.pane) {
        Column(Modifier.padding(horizontal = 20.dp).padding(bottom = 16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("Containers", style = MaterialTheme.typography.headlineSmall)
            val hosts = load.value?.hosts?.filter { it.containersRunning.isNotBlank() }
            if (hosts == null) Busy()
            else Column(Modifier.heightIn(max = 480.dp).verticalScroll(rememberScrollState())) {
                hosts.forEachIndexed { i, h ->
                    SectionRow(first = i == 0, onClick = { onAsset(h.asset) }) {
                        TwoLine(h.asset, null)
                        // "5 of 6"
                        val n = Regex("""\d+""").findAll(h.containersRunning).map { it.value.toInt() }.toList()
                        Tag(h.containersRunning, if (n.size == 2 && n[0] < n[1]) Urgency.SOON else Urgency.OK)
                    }
                }
            }
        }
    }
}
