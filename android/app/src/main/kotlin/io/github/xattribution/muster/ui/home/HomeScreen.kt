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
import io.github.xattribution.muster.core.Finding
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

private data class Home(val posture: Posture, val findings: List<Finding>)

@Composable
fun HomeScreen(onAsset: (String) -> Unit) {
    val load = rememberLoad("home") { api -> coroutineScope { val p = async { api.posture() }; val f = async { api.findings() }; Home(p.await(), f.await()) } }
    val h = load.value
    Page("Overview", load.refreshing, load::refresh, error = load.error.takeIf { h == null }) {
        if (h == null) {
            item { if (load.error == null) Busy() }
            return@Page
        }
        item(key = "posture") { PostureCard(h.posture) }
        val needs = h.posture.assets.filter { it.state == "out" || it.state == "partial" || it.state == "silent" }
        val overdue = h.findings.filter { it.overdue }
        if (needs.isNotEmpty() || overdue.isNotEmpty()) {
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
                    overdue.filter { f -> needs.none { it.name == f.asset } }.forEachIndexed { i, f ->
                        SectionRow(first = needs.isEmpty() && i == 0, onClick = { onAsset(f.asset) }) {
                            TwoLine(f.asset, f.title)
                            val d = dueOf(f.due, f.overdue)
                            Tag(d.text, d.urgency)
                        }
                    }
                }
            }
        }
        val coming = h.findings.filter { !it.overdue && it.due.isNotBlank() && it.riskAcceptedUntil.isBlank() }.sortedBy { it.due }.take(8)
        item(key = "coming-title") { SectionTitle("Coming up") }
        item(key = "coming") {
            Section {
                if (coming.isEmpty()) io.github.xattribution.muster.ui.common.Empty("Nothing due.")
                coming.forEachIndexed { i, f ->
                    SectionRow(first = i == 0, onClick = { onAsset(f.asset) }) {
                        TwoLine(f.asset, f.title)
                        val d = dueOf(f.due, false)
                        Tag(d.text, d.urgency)
                    }
                }
            }
        }
    }
}

@Composable
private fun PostureCard(p: Posture) {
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
            if (p.musters.size >= 2) Trend(p)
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
private fun Trend(p: Posture) {
    val t = tokens
    val vals = p.musters.map { it.posture }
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
