package io.github.xattribution.muster.ui.review

import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalContext
import io.github.xattribution.muster.graph
import io.github.xattribution.muster.ui.Page
import io.github.xattribution.muster.ui.change
import io.github.xattribution.muster.ui.common.Busy
import io.github.xattribution.muster.ui.common.Empty
import io.github.xattribution.muster.ui.common.Section
import io.github.xattribution.muster.ui.common.SectionRow
import io.github.xattribution.muster.ui.common.TwoLine
import io.github.xattribution.muster.ui.common.ago
import io.github.xattribution.muster.ui.rememberLoad
import io.github.xattribution.muster.ui.theme.tokens
import kotlinx.coroutines.launch

/** Changes since each host's baseline and disagreements with the wiki. Review never scores. */
@Composable
fun ReviewScreen() {
    val conn = LocalContext.current.graph.connection
    val scope = rememberCoroutineScope()
    var error by remember { mutableStateOf<String?>(null) }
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
                    SectionRow(first = i == 0) {
                        TwoLine(r.title, "${r.asset}, ${ago(r.seen)}")
                        TextButton(onClick = { scope.launch { change(conn, { error = it }, { it.acceptReview(r.id) }, load::refresh) } }) {
                            Text("Accept", color = tokens.link)
                        }
                    }
                }
            }
        }
    }
}
