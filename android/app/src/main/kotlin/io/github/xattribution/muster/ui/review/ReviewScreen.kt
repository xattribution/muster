package io.github.xattribution.muster.ui.review

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import io.github.xattribution.muster.core.ReviewItem
import io.github.xattribution.muster.graph
import io.github.xattribution.muster.ui.Page
import io.github.xattribution.muster.ui.assets.Pill
import io.github.xattribution.muster.ui.change
import io.github.xattribution.muster.ui.common.Busy
import io.github.xattribution.muster.ui.common.Empty
import io.github.xattribution.muster.ui.common.Mono
import io.github.xattribution.muster.ui.common.Section
import io.github.xattribution.muster.ui.common.SectionRow
import io.github.xattribution.muster.ui.common.Tag
import io.github.xattribution.muster.ui.common.TwoLine
import io.github.xattribution.muster.ui.common.Urgency
import io.github.xattribution.muster.ui.common.ago
import io.github.xattribution.muster.ui.rememberLoad
import io.github.xattribution.muster.ui.theme.SheetShape
import io.github.xattribution.muster.ui.theme.tokens
import kotlinx.coroutines.launch

/**
 * Changes since each host's baseline and disagreements with the wiki. Each one
 * opens a sheet to accept it, ignore it (kept on the asset page with the note) or
 * flag it, with a note, and to copy what Muster knows about it. Review never scores.
 */
@Composable
fun ReviewScreen() {
    val conn = LocalContext.current.graph.connection
    val scope = rememberCoroutineScope()
    var error by remember { mutableStateOf<String?>(null) }
    var open by remember { mutableStateOf<ReviewItem?>(null) }
    val load = rememberLoad("review") { it.review() }
    val items = load.value
    Page("Review", load.refreshing, load::refresh, error = error ?: load.error.takeIf { items == null }) {
        if (items == null) {
            item { if (load.error == null) Busy() }
            return@Page
        }
        item(key = "list") {
            Section {
                if (items.isEmpty()) Empty("Nothing new since each host's baseline.")
                items.forEachIndexed { i, r ->
                    SectionRow(first = i == 0, onClick = { open = r }) {
                        TwoLine(r.title, listOfNotNull("${r.asset}, ${ago(r.seen)}", r.note.ifBlank { null }).joinToString(". "))
                        if (r.flagged) Tag("Flagged", Urgency.OVER)
                    }
                }
            }
        }
    }
    open?.let { r ->
        DecideSheet(r, onDismiss = { open = null }) { decision, note ->
            open = null
            scope.launch { change(conn, { error = it }, { it.decideReview(r.id, decision, note) }, load::refresh) }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun DecideSheet(r: ReviewItem, onDismiss: () -> Unit, onDecide: (String, String) -> Unit) {
    val ctx = LocalContext.current
    var note by remember { mutableStateOf(r.note) }
    var copied by remember { mutableStateOf<String?>(null) }
    ModalBottomSheet(onDismissRequest = onDismiss, sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true), shape = SheetShape, containerColor = tokens.pane) {
        Column(
            Modifier.padding(horizontal = 20.dp).padding(bottom = 16.dp).navigationBarsPadding().verticalScroll(rememberScrollState()),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Text(r.title, style = MaterialTheme.typography.headlineSmall)
            Mono(r.detail.ifBlank { "${r.asset}: ${r.title}" }, color = tokens.ink2)
            OutlinedTextField(note, { note = it.take(500) }, label = { Text("Note, kept with the decision") }, modifier = Modifier.fillMaxWidth())
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Button(onClick = { onDecide("accept", note.trim()) }, modifier = Modifier.weight(1f),
                    colors = ButtonDefaults.buttonColors(containerColor = tokens.accent, contentColor = tokens.onAccent)) { Text("Accept") }
                Button(onClick = { onDecide("ignore", note.trim()) }, modifier = Modifier.weight(1f),
                    colors = ButtonDefaults.buttonColors(containerColor = tokens.fill, contentColor = tokens.link)) { Text("Ignore") }
                Button(onClick = { onDecide(if (r.flagged) "unflag" else "flag", note.trim()) }, modifier = Modifier.weight(1f),
                    colors = ButtonDefaults.buttonColors(containerColor = tokens.fill, contentColor = tokens.link)) { Text(if (r.flagged) "Unflag" else "Flag") }
            }
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Pill("Copy details") { copy(ctx, "Muster review", r.detail); copied = "Details copied" }
                Pill("Copy for AI") { copy(ctx, "Muster review", r.aiPrompt.ifBlank { r.detail }); copied = "Copied with a question for an AI" }
            }
            copied?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = tokens.ink3) }
        }
    }
}

private fun copy(ctx: Context, label: String, text: String) {
    ctx.getSystemService(ClipboardManager::class.java)?.setPrimaryClip(ClipData.newPlainText(label, text))
}
