package io.github.xattribution.muster.ui.updates

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.SwipeToDismissBox
import androidx.compose.material3.SwipeToDismissBoxValue
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.material3.rememberSwipeToDismissBoxState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import io.github.xattribution.muster.core.UpdateAction
import io.github.xattribution.muster.core.UpdateItem
import io.github.xattribution.muster.core.UpdatesView
import io.github.xattribution.muster.graph
import io.github.xattribution.muster.ui.Page
import io.github.xattribution.muster.ui.assets.SheetButtons
import io.github.xattribution.muster.ui.change
import io.github.xattribution.muster.ui.common.Busy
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
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

private sealed interface Sheet {
    data class Item(val it: UpdateItem) : Sheet
    data class Done(val a: UpdateAction) : Sheet
    data class All(val items: List<UpdateItem>) : Sheet
    data class Setup(val address: String, val name: String) : Sheet
}

/**
 * Updates: everything waiting, in the order Muster runs it, with Update all as the
 * one main action. Swipe a row right to update just that one; tap for its versions,
 * packages and way back. While a run goes, its steps show at the top. The history
 * below holds every update and rollback, with Roll back where there is a way back.
 */
@Composable
fun UpdatesScreen() {
    val conn = LocalContext.current.graph.connection
    val scope = rememberCoroutineScope()
    var error by remember { mutableStateOf<String?>(null) }
    var sheet by remember { mutableStateOf<Sheet?>(null) }
    val load = rememberLoad("updates", everyMs = 30_000) { it.updates() }
    val v = load.value
    // while a run goes, look every few seconds
    LaunchedEffect(v?.running != null) {
        while (load.value?.running != null) {
            delay(3_000)
            load.refresh()
        }
    }
    fun run(block: suspend (io.github.xattribution.muster.core.MusterApi) -> Unit) = scope.launch { error = null; change(conn, { error = it }, block, load::refresh) }
    Page("Updates", load.refreshing, load::refresh, error = error ?: load.error.takeIf { v == null }) {
        if (v == null) {
            item { if (load.error == null) Busy() }
            return@Page
        }
        item(key = "summary") { Summary(v) { sheet = Sheet.All(v.waiting.filter { it.can }) } }
        v.running?.let { r ->
            item(key = "run-title") { SectionTitle("Running now") }
            item(key = "run") {
                Section {
                    r.steps.forEachIndexed { i, s ->
                        SectionRow(first = i == 0, onClick = { sheet = Sheet.Done(s) }) {
                            TwoLine(title(s.asset, s.kind, s.target), s.detail.ifBlank { arrow(s.old, s.new) }.ifBlank { null })
                            if (s.state == "running") CircularProgressIndicator(Modifier.width(20.dp), color = tokens.ink3, strokeWidth = 2.dp)
                            else StateTag(s.state)
                        }
                    }
                }
            }
        }
        item(key = "w-title") { SectionTitle("Waiting") }
        item(key = "waiting") {
            Section {
                if (v.waiting.isEmpty()) Empty("Everything is current.")
                v.waiting.forEachIndexed { i, it ->
                    key(it.asset, it.kind, it.target) {
                        UpdateSwipe(enabled = it.can && v.running == null, onUpdate = { run { api -> api.update(asset = it.asset, kind = it.kind, target = it.target) } }) {
                            SectionRow(first = i == 0, onClick = { sheet = Sheet.Item(it) }) {
                                Text("${it.order}", style = MaterialTheme.typography.bodySmall, color = tokens.ink3, modifier = Modifier.width(24.dp))
                                TwoLine(itemTitle(it), if (it.can) itemSub(it) else it.why, if (it.can) null else tokens.ink3)
                                when {
                                    !it.can -> Tag("Can't run", Urgency.OPEN)
                                    it.security > 0 -> Tag("${it.security} security", Urgency.SOON)
                                    else -> Tag(undoLabel(it.undo), Urgency.OPEN)
                                }
                            }
                        }
                    }
                }
            }
        }
        if (v.recent.isNotEmpty()) {
            item(key = "h-title") { SectionTitle("History") }
            item(key = "history") {
                Section {
                    v.recent.forEachIndexed { i, a ->
                        SectionRow(first = i == 0, onClick = { sheet = Sheet.Done(a) }) {
                            TwoLine(title(a.asset, a.kind, a.target), listOfNotNull(a.detail.ifBlank { null }, a.finished.ifBlank { a.started }.ifBlank { null }?.let { ago(it) }).joinToString(", "))
                            StateTag(a.state)
                        }
                    }
                }
            }
        }
    }
    when (val s = sheet) {
        is Sheet.Item -> ItemSheet(s.it, running = v?.running != null, onDismiss = { sheet = null },
            onSetup = { sheet = Sheet.Setup(s.it.setupAddress, if (s.it.kind == "container") s.it.host else s.it.asset) }) { sheet = null; run { api -> api.update(asset = s.it.asset, kind = s.it.kind, target = s.it.target) } }
        is Sheet.Setup -> io.github.xattribution.muster.ui.settings.AddHostSheet(onDismiss = { sheet = null; load.refresh() }, startAddress = s.address, startName = s.name)
        is Sheet.Done -> DoneSheet(s.a, onDismiss = { sheet = null }) { sheet = null; run { api -> api.rollback(s.a.id) } }
        is Sheet.All -> AllSheet(s.items, onDismiss = { sheet = null }) { sheet = null; run { api -> api.update(all = true) } }
        null -> Unit
    }
}

@Composable
private fun Summary(v: UpdatesView, onAll: () -> Unit) {
    val t = tokens
    Section {
        Row(Modifier.padding(16.dp), verticalAlignment = Alignment.CenterVertically) {
            Column(Modifier.weight(1f)) {
                Text("${v.waiting.size}", style = MaterialTheme.typography.headlineLarge.copy(fontFeatureSettings = "tnum"))
                val security = v.waiting.sumOf { it.security }
                Text(listOfNotNull("waiting", "${v.can} Muster can run", security.takeIf { it > 0 }?.let { "$it security packages" }).joinToString(", "),
                    style = MaterialTheme.typography.bodySmall, color = t.ink2)
            }
            Button(onClick = onAll, enabled = v.can > 0 && v.running == null,
                colors = ButtonDefaults.buttonColors(containerColor = t.accent, contentColor = t.onAccent)) {
                Text(if (v.running != null) "Running" else "Update all")
            }
        }
    }
}

private fun itemTitle(it: UpdateItem) = when (it.kind) {
    "packages" -> "${it.asset}: ${it.count} ${if (it.count == 1) "package" else "packages"}"
    "stack" -> "${it.asset}: ${it.count} ${if (it.count == 1) "container" else "containers"}"
    "container" -> "${it.target} on ${it.host.ifBlank { it.asset }}"
    else -> it.target.ifBlank { it.asset }
}

private fun itemSub(it: UpdateItem): String? = when (it.kind) {
    "packages" -> it.packages.take(3).joinToString(", ") { p -> p.name } + if (it.packages.size > 3) ", …" else ""
    "stack" -> it.items.take(2).joinToString(", ") { s -> s.substringBefore(' ') } + if (it.items.size > 2) ", …" else ""
    else -> arrow(it.current, it.available).ifBlank { null }
}

private fun title(asset: String, kind: String, target: String) = when (kind) {
    "packages" -> "$asset packages"
    "container" -> "$target on $asset"
    "stack" -> "$asset stack"
    "rollback" -> "Roll back $asset" + if (target.isNotBlank() && target != asset) " $target" else ""
    else -> target.ifBlank { asset }
}

private fun arrow(from: String, to: String) = when {
    from.isNotBlank() && to.isNotBlank() -> "$from → $to"
    to.isNotBlank() -> "→ $to"
    else -> from
}

private fun undoLabel(u: String) = when (u) {
    "snapshot" -> "Snapshot first"
    "previous image", "previous images" -> "Can roll back"
    "previous version" -> "Can roll back"
    else -> "No way back"
}

@Composable
private fun StateTag(state: String) = when (state) {
    "ok" -> Tag("Done", Urgency.OK)
    "failed" -> Tag("Failed", Urgency.OVER)
    "rolled_back" -> Tag("Rolled back", Urgency.OPEN)
    "skipped" -> Tag("Skipped", Urgency.OPEN)
    "interrupted" -> Tag("Interrupted", Urgency.SOON)
    "queued" -> Tag("Queued", Urgency.OPEN)
    else -> Tag("Running", Urgency.OPEN)
}

/** Swipe right reveals Update in the accent. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun UpdateSwipe(enabled: Boolean, onUpdate: () -> Unit, content: @Composable () -> Unit) {
    val state = rememberSwipeToDismissBoxState(confirmValueChange = {
        if (it == SwipeToDismissBoxValue.StartToEnd) onUpdate()
        false // the row stays; the list refreshes with it running
    })
    SwipeToDismissBox(state = state, enableDismissFromStartToEnd = enabled, enableDismissFromEndToStart = false, backgroundContent = {
        Box(Modifier.fillMaxSize().background(tokens.accent).padding(horizontal = 20.dp), contentAlignment = Alignment.CenterStart) {
            Text("Update", style = MaterialTheme.typography.labelLarge, color = tokens.onAccent)
        }
    }) {
        Box(Modifier.background(tokens.pane)) { content() }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun ItemSheet(it: UpdateItem, running: Boolean, onDismiss: () -> Unit, onSetup: () -> Unit, onUpdate: () -> Unit) {
    val t = tokens
    ModalBottomSheet(onDismissRequest = onDismiss, sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true), shape = SheetShape, containerColor = t.pane) {
        Column(Modifier.padding(horizontal = 20.dp).padding(bottom = 16.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Text(itemTitle(it), style = MaterialTheme.typography.headlineSmall)
            if (it.current.isNotBlank() || it.available.isNotBlank()) Line("Version", arrow(it.current, it.available))
            Line("Way back", when (it.undo) {
                "snapshot" -> "A Proxmox snapshot is taken first"
                "previous image" -> "The earlier image stays on the host"
                "previous images" -> "The stack's earlier images stay on the host"
                "previous version" -> "TrueNAS rolls back to the earlier version"
                else -> "None: this can't be undone from Muster"
            })
            if (it.note.isNotBlank()) Text(it.note, style = MaterialTheme.typography.bodyMedium, color = t.soon)
            if (!it.can) Text(it.why, style = MaterialTheme.typography.bodyMedium, color = t.ink2)
            if (it.packages.isNotEmpty() || it.items.isNotEmpty()) {
                Column(Modifier.heightIn(max = 280.dp).verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    it.packages.forEach { p ->
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Text(p.name, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.weight(1f))
                            if (p.security) Tag("Security", Urgency.SOON)
                        }
                        Mono(arrow(p.from, p.to))
                    }
                    it.items.forEach { s -> Text(s, style = MaterialTheme.typography.bodyMedium, color = t.ink2) }
                }
            }
            if (it.can) SheetButtons(if (running) "Running" else "Update", enabled = !running, onDismiss, onAction = onUpdate)
            else if (it.setupAddress.isNotBlank()) SheetButtons("Set up again", enabled = true, onDismiss, onAction = onSetup)
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun AllSheet(items: List<UpdateItem>, onDismiss: () -> Unit, onRun: () -> Unit) {
    val t = tokens
    ModalBottomSheet(onDismissRequest = onDismiss, sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true), shape = SheetShape, containerColor = t.pane) {
        Column(Modifier.padding(horizontal = 20.dp).padding(bottom = 16.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Text("Update ${items.size} in this order", style = MaterialTheme.typography.headlineSmall)
            Text("One at a time, each checked before the next. It stops at the first one that fails, with its way back ready. Nothing reboots.",
                style = MaterialTheme.typography.bodyMedium, color = t.ink2)
            Column(Modifier.heightIn(max = 320.dp).verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                items.forEachIndexed { i, it ->
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text("${i + 1}", style = MaterialTheme.typography.bodySmall, color = t.ink3, modifier = Modifier.width(24.dp))
                        Text(itemTitle(it), style = MaterialTheme.typography.bodyMedium, modifier = Modifier.weight(1f))
                        if (it.undo.isBlank()) Tag("No way back", Urgency.SOON)
                    }
                }
            }
            SheetButtons("Update ${items.size}", enabled = items.isNotEmpty(), onDismiss, onAction = onRun)
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun DoneSheet(a: UpdateAction, onDismiss: () -> Unit, onRollback: () -> Unit) {
    val t = tokens
    ModalBottomSheet(onDismissRequest = onDismiss, sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true), shape = SheetShape, containerColor = t.pane) {
        Column(Modifier.padding(horizontal = 20.dp).padding(bottom = 16.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(title(a.asset, a.kind, a.target), style = MaterialTheme.typography.headlineSmall, modifier = Modifier.weight(1f))
                StateTag(a.state)
            }
            if (a.detail.isNotBlank()) Text(a.detail, style = MaterialTheme.typography.bodyMedium, color = if (a.state == "failed") t.bad else t.ink2)
            if (a.old.isNotBlank() || a.new.isNotBlank()) Line("Version", arrow(a.old, a.new))
            Line("From", a.source)
            if (a.started.isNotBlank()) Line("Started", ago(a.started))
            if (a.log.isNotBlank()) {
                Column(Modifier.fillMaxWidth().heightIn(max = 240.dp).verticalScroll(rememberScrollState()).background(t.fill).padding(10.dp)) { Mono(a.log) }
            }
            if (a.canUndo) SheetButtons("Roll back", enabled = true, onDismiss, destructive = true, onAction = onRollback)
        }
    }
}

@Composable
private fun Line(label: String, value: String) {
    Row {
        Text(label, style = MaterialTheme.typography.bodyMedium, color = tokens.ink3, modifier = Modifier.width(96.dp))
        Text(value, style = MaterialTheme.typography.bodyMedium, color = tokens.ink2)
    }
}
