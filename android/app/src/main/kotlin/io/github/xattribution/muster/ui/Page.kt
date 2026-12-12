package io.github.xattribution.muster.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.runtime.snapshotFlow
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import io.github.xattribution.muster.data.Link
import io.github.xattribution.muster.graph
import io.github.xattribution.muster.ui.common.readable
import io.github.xattribution.muster.ui.theme.tokens

/** How the app reaches Muster, for the line under each title. */
@Composable
fun linkLine(): Pair<String, Boolean> {
    val link by LocalContext.current.graph.connection.status.collectAsState()
    return when (val l = link) {
        is Link.Online -> (if (l.tethered) "Connected from anywhere" else if (l.atHome) "Connected at home" else "Connected") to false
        is Link.Offline -> l.message to true
        is Link.Disabled -> l.message to true
        Link.Removed -> "This phone was removed from Muster" to true
        Link.Unknown -> "Connecting" to false
    }
}

/**
 * A screen: a large title that scrolls with the content, the connection state
 * under it, then rounded sections on the page. Pull down to refresh.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun Page(title: String, refreshing: Boolean, onRefresh: () -> Unit, error: String? = null, place: String = title, content: LazyListScope.() -> Unit) {
    val (line, bad) = linkLine()
    // where the page is scrolled to lives with the app, not this composition: a page
    // that is built again (a change, a refresh, a fold) opens at the same place
    val places = LocalContext.current.graph.places
    val list = remember(place) { places[place].let { LazyListState(it?.first ?: 0, it?.second ?: 0) } }
    LaunchedEffect(list) {
        // only while the content is there: a page still loading would save "the top" over it
        snapshotFlow { if (list.layoutInfo.totalItemsCount > 2) list.firstVisibleItemIndex to list.firstVisibleItemScrollOffset else null }
            .collect { if (it != null) places[place] = it }
    }
    val t = tokens
    val insets = WindowInsets.safeDrawing.asPaddingValues()
    // the spinner shows for a pull, not for background refreshes
    var pulled by remember { mutableStateOf(false) }
    LaunchedEffect(refreshing) { if (!refreshing) pulled = false }
    PullToRefreshBox(isRefreshing = pulled && refreshing, onRefresh = { pulled = true; onRefresh() }, modifier = Modifier.fillMaxSize()) {
        Box(Modifier.fillMaxSize(), contentAlignment = Alignment.TopCenter) {
            LazyColumn(
                Modifier.readable().fillMaxWidth(),
                state = list,
                contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = insets.calculateTopPadding() + 24.dp, bottom = 24.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                item(key = "title") {
                    Text(title, style = MaterialTheme.typography.headlineLarge, modifier = Modifier.padding(start = 4.dp))
                    Text(error ?: line, style = MaterialTheme.typography.bodySmall, color = if (error != null || bad) t.bad else t.ink3,
                        modifier = Modifier.padding(start = 4.dp, top = 2.dp, bottom = 8.dp))
                }
                content()
            }
        }
    }
}
