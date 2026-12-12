package io.github.xattribution.muster.ui.assets

import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import androidx.compose.material3.adaptive.ExperimentalMaterial3AdaptiveApi
import androidx.compose.material3.adaptive.layout.AnimatedPane
import androidx.compose.material3.adaptive.layout.ListDetailPaneScaffoldRole
import androidx.compose.material3.adaptive.layout.PaneAdaptedValue
import androidx.compose.material3.adaptive.navigation.NavigableListDetailPaneScaffold
import androidx.compose.material3.adaptive.navigation.rememberListDetailPaneScaffoldNavigator
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.runtime.rememberCoroutineScope
import io.github.xattribution.muster.core.AssetView
import io.github.xattribution.muster.ui.Page
import io.github.xattribution.muster.ui.common.Busy
import io.github.xattribution.muster.ui.common.Centered
import io.github.xattribution.muster.ui.common.Empty
import io.github.xattribution.muster.ui.common.Section
import io.github.xattribution.muster.ui.common.SectionRow
import io.github.xattribution.muster.ui.common.SectionTitle
import io.github.xattribution.muster.ui.common.Tag
import io.github.xattribution.muster.ui.common.TwoLine
import io.github.xattribution.muster.ui.common.Urgency
import io.github.xattribution.muster.ui.rememberLoad
import io.github.xattribution.muster.ui.theme.tokens
import androidx.compose.material3.Text
import kotlinx.coroutines.launch

val tierLabel = mapOf("internet" to "Internet-facing", "core" to "Core", "internal" to "Internal")

fun stateTag(a: AssetView): Pair<String, Urgency> = when (a.state) {
    "in" -> "In policy" to Urgency.OK
    "partial" -> "Partly out" to Urgency.SOON
    "out" -> "Out" to Urgency.OVER
    "silent" -> "No answer" to Urgency.UNK
    "maint" -> "Maintenance" to Urgency.OPEN
    else -> (if (a.counted) "Not scored" else "Hidden") to Urgency.OPEN
}

/** Assets: one pane on the cover screen, list and detail side by side unfolded. */
@OptIn(ExperimentalMaterial3AdaptiveApi::class)
@Composable
fun AssetsScreen(open: String?, onOpened: () -> Unit) {
    val navigator = rememberListDetailPaneScaffoldNavigator<String>()
    val scope = rememberCoroutineScope()
    val twoPane = navigator.scaffoldValue[ListDetailPaneScaffoldRole.List] == PaneAdaptedValue.Expanded &&
        navigator.scaffoldValue[ListDetailPaneScaffoldRole.Detail] == PaneAdaptedValue.Expanded
    LaunchedEffect(open) {
        if (open != null) {
            navigator.navigateTo(ListDetailPaneScaffoldRole.Detail, open)
            onOpened()
        }
    }
    var view by rememberSaveable { mutableStateOf("list") }
    val load = rememberLoad("assets") { api -> coroutineScope { val p = async { api.posture() }; val a = async { api.assets() }; p.await().assets to a.await() } }
    NavigableListDetailPaneScaffold(
        navigator = navigator,
        listPane = {
            AnimatedPane {
                val selected = navigator.currentDestination?.contentKey?.takeIf { twoPane }
                val openAsset: (String) -> Unit = { name -> scope.launch { navigator.navigateTo(ListDetailPaneScaffoldRole.Detail, name) } }
                val toggle: @Composable () -> Unit = { Segmented(listOf("list", "map"), view, { if (it == "list") "List" else "Map" }) { view = it } }
                if (view == "map") MapPane(toggle, openAsset)
                else AssetList(load.value, load.error, load.refreshing, load::refresh, selected, toggle, openAsset)
            }
        },
        detailPane = {
            AnimatedPane {
                val name = navigator.currentDestination?.contentKey
                if (name == null) Centered { Text("Choose an asset", color = tokens.ink3) }
                else AssetDetailPane(name, showBack = !twoPane, onBack = { scope.launch { navigator.navigateBack() } }, onChanged = load::refresh)
            }
        },
    )
}

@Composable
private fun AssetList(
    data: Pair<List<AssetView>, List<AssetView>>?, error: String?, refreshing: Boolean, refresh: () -> Unit,
    selected: String?, toggle: @Composable () -> Unit, onOpen: (String) -> Unit,
) {
    Page("Assets", refreshing, refresh, error = error.takeIf { data == null }) {
        item(key = "view") { toggle() }
        if (data == null) {
            item { if (error == null) Busy() }
            return@Page
        }
        val (scored, all) = data
        val hidden = all.filter { !it.counted }
        val groups = listOf(
            "Needs you" to scored.filter { it.state in setOf("out", "partial", "silent") },
            "In maintenance" to scored.filter { it.state == "maint" },
            "In policy" to scored.filter { it.state == "in" }.sortedWith(compareBy({ listOf("internet", "core", "internal").indexOf(it.tier) }, { it.name })),
            "Hidden" to hidden,
        ).filter { it.second.isNotEmpty() }
        if (groups.isEmpty()) item { Section { Empty("No assets yet. Connect systems in Muster's Settings.") } }
        groups.forEach { (title, list) ->
            item(key = "t-$title") { SectionTitle(title) }
            item(key = "g-$title") {
                Section {
                    list.forEachIndexed { i, a ->
                        SectionRow(first = i == 0, onClick = { onOpen(a.name) }, selected = a.name == selected) {
                            TwoLine(a.name, listOf(tierLabel[a.tier] ?: a.tier, a.why.ifBlank { a.label }).filter { it.isNotBlank() }.joinToString(", "))
                            val (text, u) = stateTag(a)
                            Tag(text, u)
                        }
                    }
                }
            }
        }
    }
}
