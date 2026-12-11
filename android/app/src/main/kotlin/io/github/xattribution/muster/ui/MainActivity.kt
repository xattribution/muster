package io.github.xattribution.muster.ui

import android.content.Intent
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.runtime.mutableStateOf
import io.github.xattribution.muster.graph
import io.github.xattribution.muster.ui.theme.MusterTheme

class MainActivity : ComponentActivity() {
    /** A muster://pair link this activity was opened with (from a QR scanned in another app). */
    private val pairLink = mutableStateOf<String?>(null)

    override fun onCreate(savedInstanceState: Bundle?) {
        enableEdgeToEdge()
        super.onCreate(savedInstanceState)
        pairLink.value = linkOf(intent)
        // a fresh launch checks Muster for a newer app (a rotation or fold doesn't)
        if (savedInstanceState == null && graph.device.current != null) graph.updater.check()
        setContent {
            MusterTheme {
                MusterUi(pairLink = pairLink.value, onLinkUsed = { pairLink.value = null })
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        linkOf(intent)?.let { pairLink.value = it }
    }

    private fun linkOf(i: Intent?) = i?.data?.takeIf { it.scheme == "muster" && it.host == "pair" }?.toString()
}
