package io.github.xattribution.muster.ui.assets

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.outlined.ArrowBack
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import io.github.xattribution.muster.core.AssetDetail
import io.github.xattribution.muster.core.Finding
import io.github.xattribution.muster.graph
import io.github.xattribution.muster.ui.Page
import io.github.xattribution.muster.ui.change
import io.github.xattribution.muster.ui.common.Busy
import io.github.xattribution.muster.ui.common.Empty
import io.github.xattribution.muster.ui.common.Meter
import io.github.xattribution.muster.ui.common.Mono
import io.github.xattribution.muster.ui.common.Section
import io.github.xattribution.muster.ui.common.SectionRow
import io.github.xattribution.muster.ui.common.SectionTitle
import io.github.xattribution.muster.ui.common.Tag
import io.github.xattribution.muster.ui.common.TwoLine
import io.github.xattribution.muster.ui.common.Urgency
import io.github.xattribution.muster.ui.common.ago
import io.github.xattribution.muster.ui.common.day
import io.github.xattribution.muster.ui.common.dueOf
import io.github.xattribution.muster.ui.common.span
import io.github.xattribution.muster.ui.rememberLoad
import io.github.xattribution.muster.ui.theme.SheetShape
import io.github.xattribution.muster.ui.theme.tokens
import kotlinx.coroutines.launch
import kotlin.math.roundToInt

private sealed interface Sheet {
    data class Risk(val f: Finding) : Sheet
    data object Maintenance : Sheet
}

@Composable
fun AssetDetailPane(name: String, showBack: Boolean, onBack: () -> Unit, onChanged: () -> Unit) {
    val conn = LocalContext.current.graph.connection
    val scope = rememberCoroutineScope()
    var error by remember(name) { mutableStateOf<String?>(null) }
    var sheet by remember(name) { mutableStateOf<Sheet?>(null) }
    val load = rememberLoad("asset", name) { it.asset(name) }
    val after: () -> Unit = { load.refresh(); onChanged() }
    fun run(block: suspend (io.github.xattribution.muster.core.MusterApi) -> Unit) = scope.launch { error = null; change(conn, { error = it }, block, after) }
    val d = load.value
    Column {
        if (showBack) IconButton(onClick = onBack, modifier = Modifier.padding(start = 8.dp, top = 8.dp)) {
            Icon(Icons.AutoMirrored.Outlined.ArrowBack, contentDescription = "Back")
        }
        Page(name, load.refreshing, load::refresh, error = error ?: load.error.takeIf { d == null }) {
            if (d == null) {
                item { if (load.error == null) Busy() }
                return@Page
            }
            item(key = "state") { Header(d) }
            if (d.console == "terminal") item(key = "console") {
                val g = LocalContext.current.graph
                Section {
                    SectionRow(first = true, onClick = { g.console.value = name }) {
                        TwoLine("Terminal", "Opens a shell on $name with a five-minute certificate")
                        Pill("Open") { g.console.value = name }
                    }
                }
            }
            item(key = "f-title") { SectionTitle("Findings") }
            item(key = "findings") {
                Section {
                    if (d.openFindings.isEmpty()) Empty("Nothing open.")
                    d.openFindings.forEachIndexed { i, f ->
                        SectionRow(first = i == 0, onClick = { if (f.riskAcceptedUntil.isBlank()) sheet = Sheet.Risk(f) }) {
                            TwoLine(f.title, listOf(f.severity, f.detail).filter { it.isNotBlank() }.joinToString(", "))
                            when {
                                f.riskAcceptedUntil.isNotBlank() -> Tag("Accepted", Urgency.OPEN)
                                f.due.isBlank() -> Tag("Watching", Urgency.OPEN)
                                else -> dueOf(f.due, f.overdue).let { Tag(it.text, it.urgency) }
                            }
                        }
                    }
                }
            }
            d.host?.let { h ->
                item(key = "h-title") { SectionTitle("Host") }
                item(key = "host") {
                    Section {
                        Line("System", first = true) { Text(h.os, style = MaterialTheme.typography.bodySmall, color = tokens.ink2) }
                        Line("Kernel") { Mono(if (h.kernelInstalled.isNotBlank() && h.kernelInstalled != h.kernelRunning) "${h.kernelRunning} → ${h.kernelInstalled}" else h.kernelRunning) }
                        if (h.cpus > 0) {
                            Line("CPU") { Meter(h.cpuPct, "${h.cpuPct.roundToInt()}%") }
                            Line("Memory") { Meter(h.memPct, "${h.memPct.roundToInt()}%") }
                        }
                        h.disks.forEach { disk -> Line("Disk ${disk.mount}") { Meter(disk.pct, "${disk.pct.roundToInt()}%") } }
                        if (h.gpu.isNotBlank()) Line("GPU") { Text(h.gpu.substringBefore(','), style = MaterialTheme.typography.bodySmall, color = tokens.ink2) }
                        Line("Up") { Text(span(h.uptime), style = MaterialTheme.typography.bodySmall, color = tokens.ink2) }
                        Line("Pending packages") { Text("${h.pending}", style = MaterialTheme.typography.bodySmall, color = tokens.ink2) }
                        if (h.servicesFailed.isNotEmpty()) Line("Failed services") { Mono(h.servicesFailed.joinToString(", "), tokens.bad) }
                    }
                }
                if (h.containers.isNotEmpty()) {
                    item(key = "c-title") { SectionTitle("Containers") }
                    item(key = "containers") {
                        Section {
                            h.containers.forEachIndexed { i, c ->
                                SectionRow(first = i == 0) {
                                    TwoLine(c.name, c.image)
                                    Tag(c.status.substringBefore(" (").ifBlank { c.state }, if (c.state == "running") Urgency.OK else Urgency.OPEN)
                                }
                            }
                        }
                    }
                }
                if (h.listeners.isNotEmpty()) {
                    item(key = "l-title") { SectionTitle("Listening") }
                    item(key = "listening") {
                        Section {
                            h.listeners.forEachIndexed { i, l ->
                                SectionRow(first = i == 0) {
                                    TwoLine("${l.port} ${l.proto}", l.proc.ifBlank { null })
                                    Mono(l.addr.substringBefore(", ").substringBeforeLast(':'))
                                }
                            }
                        }
                    }
                }
                item(key = "s-title") { SectionTitle("Sessions") }
                item(key = "sessions") {
                    Section {
                        if (h.sessions.isEmpty() && h.logins.isEmpty()) Empty("Nobody signed in.")
                        h.sessions.forEachIndexed { i, s -> SectionRow(first = i == 0) { TwoLine(s.user, listOf(s.from.ifBlank { s.tty }, "since ${s.since}").joinToString(", ")) } }
                        h.logins.forEachIndexed { i, l -> SectionRow(first = h.sessions.isEmpty() && i == 0) { TwoLine(l.user, "${l.from}, ${l.`when`}", tokens.ink3) } }
                    }
                }
            }
            d.guest?.let { g ->
                item(key = "g-title") { SectionTitle("Proxmox guest") }
                item(key = "guest") {
                    Section {
                        Line("Guest", first = true) { Text("${g.type} ${g.vmid} on ${g.node}", style = MaterialTheme.typography.bodySmall, color = tokens.ink2) }
                        Line("CPU") { Meter(g.cpuPct, "${g.cpuPct.roundToInt()}%") }
                        Line("Memory") { Meter(g.memPct, "${g.memPct.roundToInt()}%") }
                        Line("Backups") { Text(if (g.lastBackup > 0) "${g.backups}, last ${java.time.Instant.ofEpochSecond(g.lastBackup).let { day(it.toString()) }}" else "None found", style = MaterialTheme.typography.bodySmall, color = if (g.lastBackup > 0) tokens.ink2 else tokens.bad) }
                    }
                }
            }
            d.wiki?.let { w ->
                item(key = "w-title") { SectionTitle("Wiki") }
                item(key = "wiki") {
                    Section {
                        if (w.role.isNotBlank()) Line("Role", first = true) { Text(w.role, style = MaterialTheme.typography.bodySmall, color = tokens.ink2) }
                        if (w.ip.isNotBlank()) Line("Address", first = w.role.isBlank()) { Mono(w.ip) }
                        if (w.summary.isNotBlank()) SectionRow(first = w.role.isBlank() && w.ip.isBlank()) { Text(w.summary, style = MaterialTheme.typography.bodySmall, color = tokens.ink2) }
                    }
                }
            }
            item(key = "settings-title") { SectionTitle("Settings") }
            item(key = "settings") {
                Section {
                    Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        Text("Tier", style = MaterialTheme.typography.bodySmall, color = tokens.ink3)
                        Segmented(listOf("internet", "core", "internal"), d.asset.tier, { tierLabel[it] ?: it }) { t -> run { it.setTier(name, t) } }
                    }
                    Line("Maintenance") {
                        if (d.asset.maintenanceUntil.isNotBlank()) {
                            Text("until ${day(d.asset.maintenanceUntil)}", style = MaterialTheme.typography.bodySmall, color = tokens.ink2)
                            Pill("End") { run { it.setMaintenance(name, 0) } }
                        } else Pill("Start") { sheet = Sheet.Maintenance }
                    }
                    Line("Counted in posture") {
                        Switch(d.asset.counted, onCheckedChange = { c -> run { it.setCounted(name, c) } },
                            colors = SwitchDefaults.colors(checkedTrackColor = tokens.ok, checkedThumbColor = androidx.compose.ui.graphics.Color.White, uncheckedTrackColor = tokens.fill, uncheckedBorderColor = tokens.fill))
                    }
                }
            }
            item { Spacer(Modifier.height(24.dp)) }
        }
    }
    when (val s = sheet) {
        is Sheet.Risk -> RiskSheet(s.f, onDismiss = { sheet = null }) { days, reason -> sheet = null; run { it.acceptRisk(s.f.id, days, reason) } }
        Sheet.Maintenance -> MaintenanceSheet(name, onDismiss = { sheet = null }) { days, note -> sheet = null; run { it.setMaintenance(name, days, note) } }
        null -> Unit
    }
}

@Composable
private fun Header(d: AssetDetail) {
    val a = d.asset
    Section {
        SectionRow(first = true) {
            TwoLine(a.label.ifBlank { a.kind }, listOfNotNull(tierLabel[a.tier], a.parent.ifBlank { null }?.let { "on $it" }, a.lastSeen.ifBlank { null }?.let { "reported ${ago(it)}" }).joinToString(", "))
            val (text, u) = stateTag(a)
            Tag(text, u)
        }
        if (a.why.isNotBlank()) SectionRow(first = false) { Text(a.why, style = MaterialTheme.typography.bodySmall, color = tokens.ink2) }
    }
}

@Composable
private fun Line(label: String, first: Boolean = false, content: @Composable () -> Unit) {
    SectionRow(first = first) {
        Text(label, style = MaterialTheme.typography.bodyMedium, color = tokens.ink2, modifier = Modifier.weight(1f))
        content()
    }
}

/** A gray pill for secondary actions; its text is the link color. */
@Composable
fun Pill(text: String, onClick: () -> Unit) {
    Text(text, style = MaterialTheme.typography.labelLarge, color = tokens.link,
        modifier = Modifier.clip(RoundedCornerShape(50)).background(tokens.fill).clickable(onClick = onClick).padding(horizontal = 14.dp, vertical = 6.dp))
}

/** A segmented control: gray track, solid thumb on the current choice. */
@Composable
fun Segmented(options: List<String>, selected: String, label: (String) -> String, onSelect: (String) -> Unit) {
    Row(Modifier.fillMaxWidth().clip(RoundedCornerShape(10.dp)).background(tokens.fill).padding(2.dp), horizontalArrangement = Arrangement.spacedBy(2.dp)) {
        options.forEach { o ->
            val on = o == selected
            Text(label(o), style = MaterialTheme.typography.labelMedium, color = tokens.ink, maxLines = 1,
                textAlign = androidx.compose.ui.text.style.TextAlign.Center,
                modifier = Modifier.weight(1f).clip(RoundedCornerShape(8.dp)).then(if (on) Modifier.background(tokens.thumb) else Modifier)
                    .clickable(enabled = !on) { onSelect(o) }.padding(vertical = 8.dp))
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun RiskSheet(f: Finding, onDismiss: () -> Unit, onAccept: (Int, String) -> Unit) {
    var days by remember { mutableStateOf("30") }
    var reason by remember { mutableStateOf("") }
    ModalBottomSheet(onDismissRequest = onDismiss, sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true), shape = SheetShape, containerColor = tokens.pane) {
        Column(Modifier.padding(horizontal = 20.dp).padding(bottom = 16.dp).navigationBarsPadding(), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Text("Accept the risk", style = MaterialTheme.typography.headlineSmall)
            Text("${f.asset}: ${f.title}", style = MaterialTheme.typography.bodyMedium, color = tokens.ink2)
            OutlinedTextField(reason, { reason = it }, label = { Text("Reason") }, modifier = Modifier.fillMaxWidth())
            OutlinedTextField(days, { days = it.filter(Char::isDigit).take(2) }, label = { Text("Days") }, singleLine = true,
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number), modifier = Modifier.fillMaxWidth())
            SheetButtons("Accept", enabled = reason.isNotBlank() && (days.toIntOrNull() ?: 0) in 1..90, onDismiss) { onAccept(days.toInt(), reason.trim()) }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun MaintenanceSheet(name: String, onDismiss: () -> Unit, onStart: (Int, String) -> Unit) {
    var days by remember { mutableStateOf("3") }
    var note by remember { mutableStateOf("") }
    ModalBottomSheet(onDismissRequest = onDismiss, sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true), shape = SheetShape, containerColor = tokens.pane) {
        Column(Modifier.padding(horizontal = 20.dp).padding(bottom = 16.dp).navigationBarsPadding(), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Text("Maintenance for $name", style = MaterialTheme.typography.headlineSmall)
            OutlinedTextField(days, { days = it.filter(Char::isDigit).take(2) }, label = { Text("Days") }, singleLine = true,
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number), modifier = Modifier.fillMaxWidth())
            OutlinedTextField(note, { note = it }, label = { Text("Note") }, modifier = Modifier.fillMaxWidth())
            SheetButtons("Start", enabled = (days.toIntOrNull() ?: 0) in 1..90, onDismiss) { onStart(days.toInt(), note.trim()) }
        }
    }
}

/** Cancel and the action side by side, the action in solid accent. */
@Composable
fun SheetButtons(action: String, enabled: Boolean, onCancel: () -> Unit, destructive: Boolean = false, onAction: () -> Unit) {
    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(12.dp), verticalAlignment = Alignment.CenterVertically) {
        Button(onClick = onCancel, modifier = Modifier.weight(1f), colors = ButtonDefaults.buttonColors(containerColor = tokens.fill, contentColor = tokens.link)) { Text("Cancel") }
        Button(onClick = onAction, enabled = enabled, modifier = Modifier.weight(1f),
            colors = ButtonDefaults.buttonColors(containerColor = if (destructive) tokens.bad else tokens.accent, contentColor = androidx.compose.ui.graphics.Color.White)) { Text(action) }
    }
}
