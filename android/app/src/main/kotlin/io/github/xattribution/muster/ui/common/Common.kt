package io.github.xattribution.muster.ui.common

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import io.github.xattribution.muster.core.ChannelException
import io.github.xattribution.muster.core.MusterApiException
import io.github.xattribution.muster.core.NotPairedException
import io.github.xattribution.muster.core.UnreachableException
import io.github.xattribution.muster.ui.theme.SectionShape
import io.github.xattribution.muster.ui.theme.TagShape
import io.github.xattribution.muster.ui.theme.tokens
import java.time.Duration
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale

fun friendly(e: Throwable): String = when (e) {
    is UnreachableException -> "Can't reach Muster right now."
    is NotPairedException, is ChannelException, is MusterApiException -> e.message ?: "Something went wrong."
    else -> e.message ?: "Something went wrong."
}

// ---- time, the way the web UI writes it: Fri 11 Dec, 06:00 in local time, 24-hour ----

fun instant(iso: String): Instant? = runCatching { Instant.parse(iso) }.getOrNull()

private val dayFmt = DateTimeFormatter.ofPattern("EEE dd MMM", Locale.US)
private val clockFmt = DateTimeFormatter.ofPattern("HH:mm", Locale.US)
private val dayClockFmt = DateTimeFormatter.ofPattern("EEE HH:mm", Locale.US)

fun day(iso: String): String = instant(iso)?.atZone(ZoneId.systemDefault())?.format(dayFmt) ?: ""
fun clock(iso: String): String = instant(iso)?.atZone(ZoneId.systemDefault())?.format(clockFmt) ?: ""

/** "4 min ago", "3 h ago", "2 d ago". */
fun ago(iso: String, now: Instant = Instant.now()): String {
    val t = instant(iso) ?: return "never"
    val s = Duration.between(t, now).seconds
    return when {
        s < 90 -> "just now"
        s < 3600 -> "${s / 60} min ago"
        s < 48 * 3600 -> "${s / 3600} h ago"
        else -> "${s / 86400} d ago"
    }
}

fun span(seconds: Long): String = when {
    seconds <= 0 -> ""
    seconds < 3600 -> "${maxOf(1, seconds / 60)} min"
    seconds < 72 * 3600 -> "${seconds / 3600} h"
    else -> "${seconds / 86400} d"
}

/** A due tag: overdue in red, due within 72 hours in orange, later in gray. */
enum class Urgency { OVER, SOON, OPEN, OK, UNK }

data class Due(val text: String, val urgency: Urgency)

fun dueOf(dueIso: String, overdue: Boolean, now: Instant = Instant.now()): Due {
    val t = instant(dueIso) ?: return Due("watching", Urgency.OPEN)
    val s = Duration.between(now, t).seconds
    return when {
        overdue || s < 0 -> Due("${span(-s).ifEmpty { "1 min" }} over", Urgency.OVER)
        s < 72 * 3600 -> Due(t.atZone(ZoneId.systemDefault()).format(dayClockFmt), Urgency.SOON)
        else -> Due(t.atZone(ZoneId.systemDefault()).format(DateTimeFormatter.ofPattern("EEE dd", Locale.US)), Urgency.OPEN)
    }
}

// ---- building blocks ----

/** A section title above its section, outside it. */
@Composable
fun SectionTitle(text: String, modifier: Modifier = Modifier, trailing: (@Composable RowScope.() -> Unit)? = null) {
    Row(modifier.fillMaxWidth().padding(start = 4.dp, end = 4.dp, top = 8.dp, bottom = 8.dp), verticalAlignment = Alignment.CenterVertically) {
        Text(text, style = MaterialTheme.typography.headlineSmall, modifier = Modifier.weight(1f))
        trailing?.invoke(this)
    }
}

/** A rounded section on the page: lighter than the page, no border or shadow. */
@Composable
fun Section(modifier: Modifier = Modifier, content: @Composable ColumnScope.() -> Unit) {
    Column(modifier.fillMaxWidth().clip(SectionShape).background(tokens.pane), content = content)
}

/** One row in a section, with a rule above every row but the first. */
@Composable
fun SectionRow(first: Boolean, onClick: (() -> Unit)? = null, selected: Boolean = false, content: @Composable RowScope.() -> Unit) {
    if (!first) HorizontalDivider(Modifier.padding(start = 16.dp), color = tokens.rule)
    Row(
        Modifier.fillMaxWidth()
            .then(if (selected) Modifier.background(tokens.fill) else Modifier)
            .then(if (onClick != null) Modifier.clickable(onClick = onClick) else Modifier)
            .padding(horizontal = 16.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
        content = content,
    )
}

/** Name in semibold over a secondary line. */
@Composable
fun RowScope.TwoLine(title: String, sub: String?, subColor: Color? = null) {
    Column(Modifier.weight(1f)) {
        Text(title, style = MaterialTheme.typography.bodyLarge.copy(fontWeight = FontWeight.SemiBold), maxLines = 1, overflow = TextOverflow.Ellipsis)
        if (!sub.isNullOrBlank()) Text(sub, style = MaterialTheme.typography.bodySmall, color = subColor ?: tokens.ink2, maxLines = 2, overflow = TextOverflow.Ellipsis)
    }
}

/** A status tag: the status color as text on its dark tint; open in gray. */
@Composable
fun Tag(text: String, urgency: Urgency) {
    val t = tokens
    val (fg, bg) = when (urgency) {
        Urgency.OVER -> t.bad to t.badC
        Urgency.SOON -> t.soon to t.soonC
        Urgency.OK -> t.ok to t.okC
        Urgency.OPEN -> t.ink2 to t.fill
        Urgency.UNK -> t.unk to t.fill
    }
    Text(text, style = MaterialTheme.typography.labelMedium, color = fg, maxLines = 1,
        modifier = Modifier.clip(TagShape).background(bg).padding(horizontal = 8.dp, vertical = 4.dp))
}

/** A meter: neutral fill on a gray track, red only at 90% or more. */
@Composable
fun Meter(pct: Double?, text: String, modifier: Modifier = Modifier, width: Dp = 72.dp) {
    val t = tokens
    if (pct == null) {
        Text("—", color = t.ink3, style = MaterialTheme.typography.bodySmall, modifier = modifier)
        return
    }
    val bad = pct >= 90
    Row(modifier, verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        Box(Modifier.width(width).height(8.dp).clip(RoundedCornerShape(4.dp)).background(t.fill)) {
            Box(Modifier.fillMaxHeight().fillMaxWidth((pct / 100).coerceIn(0.0, 1.0).toFloat()).clip(RoundedCornerShape(4.dp)).background(if (bad) t.bad else t.ink2))
        }
        Text(text, style = MaterialTheme.typography.bodySmall, color = if (bad) t.bad else t.ink2, maxLines = 1)
    }
}

@Composable
fun Mono(text: String, color: Color? = null) =
    Text(text, style = MaterialTheme.typography.bodySmall.copy(fontFamily = FontFamily.Monospace), color = color ?: tokens.ink2, maxLines = 2, overflow = TextOverflow.Ellipsis)

@Composable
fun Centered(content: @Composable () -> Unit) {
    Box(Modifier.fillMaxSize().padding(24.dp), contentAlignment = Alignment.Center) { content() }
}

@Composable
fun Busy() = Centered { CircularProgressIndicator(color = tokens.ink3) }

@Composable
fun Empty(text: String) {
    Text(text, color = tokens.ink2, style = MaterialTheme.typography.bodyMedium, textAlign = TextAlign.Center,
        modifier = Modifier.fillMaxWidth().padding(20.dp))
}

/** Content width on wide screens, so lines don't run across an unfolded Fold. */
fun Modifier.readable() = this.widthIn(max = 840.dp)
