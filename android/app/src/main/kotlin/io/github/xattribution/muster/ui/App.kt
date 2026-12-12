package io.github.xattribution.muster.ui

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.outlined.Dashboard
import androidx.compose.material.icons.outlined.Dns
import androidx.compose.material.icons.outlined.FactCheck
import androidx.compose.material.icons.outlined.Settings
import androidx.compose.material.icons.outlined.Speed
import androidx.compose.material3.Badge
import androidx.compose.material3.BadgedBox
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.material3.adaptive.navigationsuite.NavigationSuiteDefaults
import androidx.compose.material3.adaptive.navigationsuite.NavigationSuiteItemColors
import androidx.compose.material3.adaptive.navigationsuite.NavigationSuiteScaffold
import androidx.compose.material3.adaptive.navigationsuite.NavigationSuiteItem
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.material3.NavigationBarItemDefaults
import androidx.compose.material3.NavigationRailItemDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalContext
import io.github.xattribution.muster.graph
import io.github.xattribution.muster.ui.assets.AssetsScreen
import io.github.xattribution.muster.ui.console.ConsoleScreen
import io.github.xattribution.muster.ui.glance.GlanceScreen
import io.github.xattribution.muster.ui.home.HomeScreen
import io.github.xattribution.muster.ui.pair.PairScreen
import io.github.xattribution.muster.ui.review.ReviewScreen
import io.github.xattribution.muster.ui.settings.SettingsScreen
import io.github.xattribution.muster.ui.theme.tokens

enum class Dest(val label: String, val icon: ImageVector) {
    HOME("Home", Icons.Outlined.Dashboard),
    GLANCE("Glance", Icons.Outlined.Speed),
    ASSETS("Assets", Icons.Outlined.Dns),
    REVIEW("Review", Icons.Outlined.FactCheck),
    SETTINGS("Settings", Icons.Outlined.Settings),
}

/** Not paired: the pairing screen. Paired: the app, with navigation that fits the window. */
@Composable
fun MusterUi(pairLink: String?, onLinkUsed: () -> Unit) {
    val g = LocalContext.current.graph
    val paired by g.device.state.collectAsState()
    if (paired == null) {
        PairScreen(initialLink = pairLink, onLinkUsed = onLinkUsed)
        return
    }
    val consoleAsset by g.console.collectAsState()
    var dest by rememberSaveable { mutableStateOf(Dest.HOME) }
    var openAsset by rememberSaveable { mutableStateOf<String?>(null) }
    val review = rememberLoad("review-count", everyMs = 120_000) { it.review().size }
    val t = tokens
    // the selected destination is a solid accent pill; everything else stays neutral
    val item = androidx.compose.material3.NavigationItemColors(
        selectedIconColor = t.onAccent, selectedTextColor = t.ink, selectedIndicatorColor = t.accent,
        unselectedIconColor = t.ink2, unselectedTextColor = t.ink2, disabledIconColor = t.ink3, disabledTextColor = t.ink3,
    )
    val toAsset: (String) -> Unit = { openAsset = it; dest = Dest.ASSETS }
    Box(Modifier.fillMaxSize()) {
    NavigationSuiteScaffold(
        containerColor = t.page,
        navigationSuiteColors = NavigationSuiteDefaults.colors(navigationBarContainerColor = t.pane, navigationRailContainerColor = t.page),
        // on the rail the destinations sit at the bottom, where thumbs reach on the unfolded screen
        navigationItemVerticalArrangement = Arrangement.Bottom,
        navigationItems = {
            Dest.entries.forEach { d ->
                val n = review.value ?: 0
                NavigationSuiteItem(
                    selected = d == dest, onClick = { dest = d },
                    icon = { Icon(d.icon, null) }, label = { Text(d.label) },
                    badge = if (d == Dest.REVIEW && n > 0) ({ Badge(containerColor = t.bad) { Text("$n") } }) else null,
                    colors = item,
                )
            }
        },
    ) {
        Box(Modifier.fillMaxSize()) {
            when (dest) {
                Dest.HOME -> HomeScreen(onAsset = toAsset, onGo = { dest = it })
                Dest.GLANCE -> GlanceScreen(onAsset = toAsset)
                Dest.ASSETS -> AssetsScreen(open = openAsset, onOpened = { openAsset = null })
                Dest.REVIEW -> ReviewScreen()
                Dest.SETTINGS -> SettingsScreen()
            }
        }
    }
    // the terminal covers everything; the screens under it keep their place
    consoleAsset?.let { ConsoleScreen(it, onClose = { g.console.value = null }) }
    }
}
