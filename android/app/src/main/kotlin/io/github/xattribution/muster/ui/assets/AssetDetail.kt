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
    var settingUp by remember(name) { mutableStateOf(false) }
    var container by remember(name) { mutableStateOf<io.github.xattribution.muster.core.Container?>(null) }
    var checking by remember(name) { mutableStateOf<String?>(null) } // "" for all of them, else the container
    var note by remember(name) { mutableStateOf<String?>(null) }
    val load = rememberLoad("asset", name) { it.asset(name) }
    val after: () -> Unit = { load.refresh(); onChanged() }
    fun run(block: suspend (io.github.xattribution.muster.core.MusterApi) -> Unit) = scope.launch { error = null; change(conn, { error = it }, block, after) }
    fun check(only: String) = scope.launch {
        checking = only
        error = null
        try {
            val r = conn.use { it.checkUpdates(name, only) }
            note = when {
                r.checked == 0 -> "Nothing to check: no registry image found."
                r.updates == 0 -> if (only.isBlank()) "Checked ${r.checked}, all current." else "$only is current."
                else -> "Checked ${r.checked}, ${r.updates} with a newer image."
            }
            after()
        } catch (e: Exception) {
            if (e is kotlinx.coroutines.CancellationException) throw e
            error = io.github.xattribution.muster.ui.common.friendly(e)
        } finally {
            checking = null
        }
    }
    val d = load.value
    Column {
        if (showBack) IconButton(onClick = onBack, modifier = Modifier.padding(start = 8.dp, top = 8.dp)) {
            Icon(Icons.AutoMirrored.Outlined.ArrowBack, contentDescription = "Back")
        }
        Page(name, load.refreshing, load::refresh, error = error ?: load.error.takeIf { d == null }, place = "asset:$name") {
            if (d == null) {
                item { if (load.error == null) Busy() }
                return@Page
            }
            item(key = "state") { Header(d) }
            if (d.console == "terminal" || d.sshAddress.isNotBlank()) item(key = "console") {
                val g = LocalContext.current.graph
                Section {
                    if (d.console == "terminal") SectionRow(first = true, onClick = { g.console.value = name }) {
                        TwoLine("Terminal", "Opens a shell on $name with a five-minute certificate")
                        Pill("Open") { g.console.value = name }
                    } else SectionRow(first = true, onClick = { settingUp = true }) {
                        TwoLine("Terminal", "Not set up yet. Sign in once as an administrator and Muster sets up its own account.")
                        Pill("Set up") { settingUp = true }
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
            val containers = d.host?.containers.orEmpty() + d.stack?.containers.orEmpty()
            if (containers.isNotEmpty()) {
                item(key = "c-title") {
                    SectionTitle("Containers") { Pill(if (checking == "") "Checking" else "Check for updates") { if (checking == null) check("") } }
                    note?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = tokens.ink2, modifier = Modifier.padding(start = 4.dp, bottom = 4.dp)) }
                }
                item(key = "containers") {
                    Section {
                        containers.forEachIndexed { i, c ->
                            val img = d.images[c.name]
                            SectionRow(first = i == 0, onClick = { container = c }) {
                                TwoLine(c.name, listOf(c.image, c.version, c.status.substringBefore(" (").ifBlank { c.state }).filter { it.isNotBlank() }.joinToString(", "))
                                when {
                                    checking == c.name -> Tag("Checking", Urgency.OPEN)
                                    img?.status == "available" -> Tag("Update available", Urgency.SOON)
                                    c.state != "running" -> Tag(c.state.ifBlank { "Stopped" }.replaceFirstChar(Char::uppercase), Urgency.OPEN)
                                    img?.status == "current" -> Tag("Current", Urgency.OK)
                                    else -> Tag("Running", Urgency.OK)
                                }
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
        Sheet.Maintenance -> MaintenanceSheet(name, onDismiss = { sheet = null }) { days, n -> sheet = null; run { it.setMaintenance(name, days, n) } }
        null -> Unit
    }
    if (settingUp) io.github.xattribution.muster.ui.settings.AddHostSheet(onDismiss = { settingUp = false; after() }, startAddress = d?.sshAddress.orEmpty(), startName = name)
    container?.let { c -> ContainerSheet(c, d?.images?.get(c.name), onDismiss = { container = null }) { container = null; check(c.name) } }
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

/** A container's image and whether its registry has a newer one, with a check right now. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun ContainerSheet(c: io.github.xattribution.muster.core.Container, img: io.github.xattribution.muster.core.ImageStatus?, onDismiss: () -> Unit, onCheck: () -> Unit) {
    ModalBottomSheet(onDismissRequest = onDismiss, sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true), shape = SheetShape, containerColor = tokens.pane) {
        Column(Modifier.padding(horizontal = 20.dp).padding(bottom = 16.dp).navigationBarsPadding(), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            Text(c.name, style = MaterialTheme.typography.headlineSmall)
            Mono(listOf(c.image, c.version).filter { it.isNotBlank() }.joinToString("  "))
            Text(c.status.ifBlank { c.state }, style = MaterialTheme.typography.bodyMedium, color = tokens.ink2)
            if (c.ports.isNotBlank()) Text(c.ports, style = MaterialTheme.typography.bodySmall, color = tokens.ink3)
            val line = when (img?.status) {
                "available" -> (if (img.latest.isNotBlank()) "Version ${img.latest} is in the registry" else "A newer image is in the registry") to tokens.soon
                "current" -> "The image is current" to tokens.ink2
                "unknown" -> "Couldn't check: ${img.why}" to tokens.ink3
                else -> "Not checked yet" to tokens.ink3
            }
            Text(line.first + (img?.checked?.takeIf { it.isNotBlank() }?.let { ", checked ${ago(it)}" } ?: ""), style = MaterialTheme.typography.bodyMedium, color = line.second)
            SheetButtons("Check now", enabled = true, onDismiss, onAction = onCheck)
        }
    }
}
