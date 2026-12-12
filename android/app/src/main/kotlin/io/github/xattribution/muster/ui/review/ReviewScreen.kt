package io.github.xattribution.muster.ui.review

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.SwipeToDismissBox
import androidx.compose.material3.SwipeToDismissBoxValue
import androidx.compose.material3.Text
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.material3.rememberSwipeToDismissBoxState
import androidx.compose.runtime.Composable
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
import io.github.xattribution.muster.core.ReviewItem
import io.github.xattribution.muster.graph
import io.github.xattribution.muster.ui.Page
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
 * Changes since each host's baseline and disagreements with the wiki. Swipe right
 * to accept, left to ignore; tap for the details and Take action, which lists every
 * choice with what it does. Review never scores.
 */
@Composable
fun ReviewScreen() {
    val conn = LocalContext.current.graph.connection
    val scope = rememberCoroutineScope()
    var error by remember { mutableStateOf<String?>(null) }
    var open by remember { mutableStateOf<ReviewItem?>(null) }
    val load = rememberLoad("review") { it.review() }
    val items = load.value
    val decide: (ReviewItem, String, String) -> Unit = { r, decision, note ->
        scope.launch { change(conn, { error = it }, { it.decideReview(r.id, decision, note) }, load::refresh) }
    }
    Page("Review", load.refreshing, load::refresh, error = error ?: load.error.takeIf { items == null }) {
        if (items == null) {
            item { if (load.error == null) Busy() }
            return@Page
        }
        item(key = "list") {
            Section {
                if (items.isEmpty()) Empty("Nothing new since each host's baseline.")
                items.forEachIndexed { i, r ->
                    key(r.id) {
                        SwipeRow(onAccept = { decide(r, "accept", r.note) }, onIgnore = { decide(r, "ignore", r.note) }) {
                            SectionRow(first = i == 0, onClick = { open = r }) {
                                TwoLine(r.title, listOfNotNull("${r.asset}, ${ago(r.seen)}", r.note.ifBlank { null }).joinToString(". "))
                                if (r.flagged) Tag("Flagged", Urgency.OVER)
                            }
                        }
                    }
                }
            }
        }
    }
    open?.let { r -> DetailSheet(r, onDismiss = { open = null }) { decision, note -> open = null; decide(r, decision, note) } }
}

/** Right reveals Accept in the accent, left reveals Ignore in gray. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun SwipeRow(onAccept: () -> Unit, onIgnore: () -> Unit, content: @Composable () -> Unit) {
    val state = rememberSwipeToDismissBoxState(confirmValueChange = {
        when (it) {
            SwipeToDismissBoxValue.StartToEnd -> onAccept()
            SwipeToDismissBoxValue.EndToStart -> onIgnore()
            SwipeToDismissBoxValue.Settled -> Unit
        }
        it != SwipeToDismissBoxValue.Settled
    })
    SwipeToDismissBox(state = state, backgroundContent = {
        val accept = state.dismissDirection == SwipeToDismissBoxValue.StartToEnd
        Box(
            Modifier.fillMaxSize().background(if (accept) tokens.accent else tokens.ink3).padding(horizontal = 20.dp),
            contentAlignment = if (accept) Alignment.CenterStart else Alignment.CenterEnd,
        ) {
            Text(if (accept) "Accept" else "Ignore", style = MaterialTheme.typography.labelLarge, color = tokens.onAccent)
        }
    }) {
        Box(Modifier.background(tokens.pane)) { content() }
    }
}

private data class Action(val decision: String?, val title: String, val what: String)

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun DetailSheet(r: ReviewItem, onDismiss: () -> Unit, onDecide: (String, String) -> Unit) {
    val ctx = LocalContext.current
    var note by remember { mutableStateOf(r.note) }
    var choosing by remember { mutableStateOf(false) }
    var copied by remember { mutableStateOf<String?>(null) }
    ModalBottomSheet(onDismissRequest = onDismiss, sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true), shape = SheetShape, containerColor = tokens.pane) {
        Column(
            Modifier.padding(horizontal = 20.dp).padding(bottom = 16.dp).navigationBarsPadding().verticalScroll(rememberScrollState()),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Text(r.title, style = MaterialTheme.typography.headlineSmall)
            if (!choosing) {
                Mono(r.detail.ifBlank { "${r.asset}: ${r.title}" }, color = tokens.ink2)
                OutlinedTextField(note, { note = it.take(500) }, label = { Text("Note, kept with the decision") }, modifier = Modifier.fillMaxWidth())
                copied?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = tokens.ink3) }
                Button(onClick = { choosing = true }, modifier = Modifier.fillMaxWidth(),
                    colors = ButtonDefaults.buttonColors(containerColor = tokens.accent, contentColor = tokens.onAccent)) { Text("Take action") }
            } else {
                val actions = listOf(
                    Action("accept", "Accept", "It's expected. It joins the host's baseline and stops showing."),
                    Action("ignore", "Ignore", "Not approved, not worth acting on. Kept on the asset page with your note."),
                    if (r.flagged) Action("unflag", "Unflag", "Take the mark off. It stays in the list.")
                    else Action("flag", "Flag", "Keep it at the top, marked, until you decide."),
                    Action(null, "Copy details", "What changed, where and when, as plain text."),
                    Action(null, "Copy for AI", "The details with a question to paste into an AI chat."),
                )
                Column(Modifier.background(tokens.fill, MaterialTheme.shapes.medium)) {
                    actions.forEachIndexed { i, a ->
                        if (i > 0) HorizontalDivider(color = tokens.rule)
                        Column(
                            Modifier.fillMaxWidth().clickable {
                                when {
                                    a.decision != null -> onDecide(a.decision, note.trim())
                                    a.title == "Copy details" -> { copy(ctx, r.detail); copied = "Details copied"; choosing = false }
                                    else -> { copy(ctx, r.aiPrompt.ifBlank { r.detail }); copied = "Copied with a question for an AI"; choosing = false }
                                }
                            }.padding(horizontal = 16.dp, vertical = 12.dp),
                            verticalArrangement = Arrangement.spacedBy(2.dp),
                        ) {
                            Text(a.title, style = MaterialTheme.typography.bodyLarge, color = tokens.ink)
                            Text(a.what, style = MaterialTheme.typography.bodySmall, color = tokens.ink2)
                        }
                    }
                }
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
                    Text("Back", style = MaterialTheme.typography.labelLarge, color = tokens.link,
                        modifier = Modifier.clickable { choosing = false }.padding(12.dp))
                }
            }
        }
    }
}

private fun copy(ctx: Context, text: String) {
    ctx.getSystemService(ClipboardManager::class.java)?.setPrimaryClip(ClipData.newPlainText("Muster review", text))
}
