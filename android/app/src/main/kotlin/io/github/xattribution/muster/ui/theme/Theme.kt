package io.github.xattribution.muster.ui.theme

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Shapes
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

/**
 * Muster's color roles (docs/UI.md section 2): every color has one job, surfaces
 * are neutral, and color appears only for status or actions. Apple's system
 * palette, with the orange pushed toward red so it never reads as gold.
 */
@Immutable
data class Tokens(
    val page: Color, val pane: Color, val fill: Color, val thumb: Color, val rule: Color,
    val ink: Color, val ink2: Color, val ink3: Color,
    val accent: Color, val onAccent: Color, val link: Color,
    val ok: Color, val okC: Color, val open: Color, val soon: Color, val soonC: Color,
    val bad: Color, val badC: Color, val unk: Color,
)

private val Dark = Tokens(
    page = Color(0xFF000000), pane = Color(0xFF1C1C1E), fill = Color(0xFF2C2C2E), thumb = Color(0xFF636366), rule = Color(0xFF38383A),
    ink = Color(0xFFFFFFFF), ink2 = Color(0xFFAEAEB2), ink3 = Color(0xFF8E8E93),
    accent = Color(0xFF0071E3), onAccent = Color.White, link = Color(0xFF0A84FF),
    ok = Color(0xFF30D158), okC = Color(0xFF0E3A1E), open = Color(0xFF48484A), soon = Color(0xFFFF8A3D), soonC = Color(0xFF45240E),
    bad = Color(0xFFFF453A), badC = Color(0xFF4A1513), unk = Color(0xFF8E8E93),
)

private val Light = Tokens(
    page = Color(0xFFF2F2F7), pane = Color(0xFFFFFFFF), fill = Color(0xFFEEEEF3), thumb = Color(0xFFFFFFFF), rule = Color(0xFFE5E5EA),
    ink = Color(0xFF000000), ink2 = Color(0xFF48484E), ink3 = Color(0xFF6C6C70),
    accent = Color(0xFF0071E3), onAccent = Color.White, link = Color(0xFF0066CC),
    ok = Color(0xFF1F8A3C), okC = Color(0xFFE2F5E7), open = Color(0xFFC7C7CC), soon = Color(0xFFC4520A), soonC = Color(0xFFFDEADC),
    bad = Color(0xFFD70015), badC = Color(0xFFFDE3E2), unk = Color(0xFF6C6C70),
)

val LocalTokens = staticCompositionLocalOf { Dark }

/** The theme's tokens, for colors Material's scheme has no slot for. */
val tokens: Tokens @Composable get() = LocalTokens.current

// One nested corner system: section 16, fill block 12, tag 8, pills fully round.
val SectionShape = RoundedCornerShape(16.dp)
val FillShape = RoundedCornerShape(12.dp)
val TagShape = RoundedCornerShape(8.dp)
val SheetShape = RoundedCornerShape(topStart = 28.dp, topEnd = 28.dp)

// The platform font with tabular numbers; sizes 13, 15, 17, 22, 34 and 56, weights 400 and 600.
private val base = TextStyle(fontFeatureSettings = "tnum")
private val type = Typography(
    displayLarge = base.copy(fontSize = 56.sp, fontWeight = FontWeight.SemiBold, lineHeight = 60.sp),
    headlineLarge = base.copy(fontSize = 34.sp, fontWeight = FontWeight.SemiBold, lineHeight = 40.sp),
    headlineSmall = base.copy(fontSize = 22.sp, fontWeight = FontWeight.SemiBold, lineHeight = 28.sp),
    titleMedium = base.copy(fontSize = 17.sp, fontWeight = FontWeight.SemiBold, lineHeight = 22.sp),
    bodyLarge = base.copy(fontSize = 15.sp, lineHeight = 20.sp),
    bodyMedium = base.copy(fontSize = 15.sp, lineHeight = 20.sp),
    bodySmall = base.copy(fontSize = 13.sp, lineHeight = 18.sp),
    labelLarge = base.copy(fontSize = 15.sp, fontWeight = FontWeight.SemiBold),
    labelMedium = base.copy(fontSize = 13.sp, fontWeight = FontWeight.SemiBold),
    labelSmall = base.copy(fontSize = 12.sp, fontWeight = FontWeight.SemiBold),
)

@Composable
fun MusterTheme(dark: Boolean = isSystemInDarkTheme(), content: @Composable () -> Unit) {
    val t = if (dark) Dark else Light
    val scheme = (if (dark) darkColorScheme() else lightColorScheme()).copy(
        primary = t.accent, onPrimary = t.onAccent,
        primaryContainer = t.accent, onPrimaryContainer = t.onAccent,
        secondaryContainer = t.accent, onSecondaryContainer = t.onAccent, // the selected destination: solid accent
        background = t.page, onBackground = t.ink,
        surface = t.page, onSurface = t.ink, onSurfaceVariant = t.ink2,
        surfaceContainerLowest = t.page, surfaceContainerLow = t.pane, surfaceContainer = t.pane,
        surfaceContainerHigh = t.pane, surfaceContainerHighest = t.fill, surfaceVariant = t.fill,
        outline = t.ink3, outlineVariant = t.rule,
        error = t.bad, onError = Color.White, errorContainer = t.badC, onErrorContainer = t.bad,
    )
    CompositionLocalProvider(LocalTokens provides t) {
        MaterialTheme(colorScheme = scheme, typography = type, shapes = Shapes(medium = FillShape, large = SectionShape), content = content)
    }
}
