package io.github.xattribution.muster

import android.content.Intent
import android.net.Uri
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.junit4.createEmptyComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollToNode
import androidx.test.core.app.ActivityScenario
import androidx.test.core.app.ApplicationProvider
import com.github.takahirom.roborazzi.captureRoboImage
import io.github.xattribution.muster.ui.MainActivity
import org.junit.AfterClass
import org.junit.Assert.assertTrue
import org.junit.BeforeClass
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.annotation.GraphicsMode

/**
 * The real app against a real Muster with demo data, at the Fold's two screens.
 * Screenshots land in app/build/outputs/roborazzi.
 */
@OptIn(ExperimentalTestApi::class)
@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class UiTest {
    companion object {
        lateinit var server: TestServer

        @BeforeClass @JvmStatic
        fun up() { server = TestServer() }

        @AfterClass @JvmStatic
        fun down() = server.close()

        const val COVER = "w412dp-h915dp-port-night-xxhdpi" // the Fold's outer screen
        const val UNFOLDED = "w880dp-h980dp-port-night-xhdpi" // opened up
        const val LIGHT = "w412dp-h915dp-port-notnight-xxhdpi"
    }

    @get:Rule
    val compose = createEmptyComposeRule()

    private fun shot(name: String) = compose.onRoot().captureRoboImage("build/outputs/roborazzi/$name.png")

    private fun waitFor(text: String, ms: Long = 30_000) {
        try {
            compose.waitUntil(ms) { compose.onAllNodesWithText(text, substring = true).fetchSemanticsNodes().isNotEmpty() }
        } catch (e: Throwable) {
            runCatching { shot("fail-$text") }
            throw AssertionError("waiting for \"$text\"; server log:\n" + runCatching { server.log.readLines().takeLast(15).joinToString("\n") }.getOrDefault(""), e)
        }
    }

    private fun pairAt(qualifiers: String, prefix: String): ActivityScenario<MainActivity> {
        RuntimeEnvironment.setQualifiers(qualifiers)
        val ctx = ApplicationProvider.getApplicationContext<android.content.Context>()
        val sc = ActivityScenario.launch<MainActivity>(Intent(Intent.ACTION_VIEW, Uri.parse(server.pairingLink()), ctx, MainActivity::class.java))
        waitFor("Pair this phone")
        shot("$prefix-pair")
        compose.onNodeWithText("Pair").performClick()
        waitFor("in policy")
        return sc
    }

    private fun tab(label: String) = compose.onAllNodesWithText(label).onFirst().performClick()

    private fun androidx.compose.ui.test.SemanticsNodeInteractionCollection.onFirst() = this[0]

    @Test
    fun cover() {
        pairAt(COVER, "cover")
        waitFor("Open findings")
        shot("cover-home")
        tab("Updates")
        waitFor("Waiting")
        shot("cover-updates")
        tab("Glance")
        waitFor("ubuntu-us-central")
        shot("cover-glance")
        compose.onNodeWithText("Connections").performClick()
        waitFor("/tcp")
        shot("cover-connections")
        compose.onNodeWithText("Hosts").performClick()
        tab("Assets")
        waitFor("tinbadger-vps")
        shot("cover-assets")
        compose.onNodeWithText("pve2").performClick()
        waitFor("Findings")
        shot("cover-asset")
        tab("Review")
        waitFor("dispatcharr")
        shot("cover-review")
        tab("Settings")
        waitFor("This phone")
        shot("cover-settings")
    }

    @Test
    fun unfolded() {
        pairAt(UNFOLDED, "open")
        waitFor("Needs you")
        shot("open-home")
        tab("Assets")
        waitFor("tinbadger-vps")
        compose.onNodeWithText("public-servr").performClick()
        waitFor("openssh-server")
        shot("open-assets")
        // list and detail side by side
        assertTrue(compose.onAllNodesWithText("tinbadger-vps").fetchSemanticsNodes().isNotEmpty())
    }

    /** A change or a refresh keeps the page where it was; it doesn't jump back to the top. */
    @Test
    fun keepsPlace() {
        pairAt(COVER, "place")
        waitFor("Open findings")
        tab("Assets")
        waitFor("tinbadger-vps")
        compose.onNodeWithText("ubuntu-us-central").performClick()
        waitFor("Findings")
        compose.onAllNodes(androidx.compose.ui.test.hasScrollToNodeAction()).let { it[it.fetchSemanticsNodes().size - 1] }.performScrollToNode(androidx.compose.ui.test.hasText("Counted in posture"))
        compose.waitForIdle()
        val before = compose.onNodeWithText("Counted in posture").fetchSemanticsNode().boundsInRoot.top
        // a real change: the tier to Core and back (an asset the other tests don't look at), each one a tool call and a refresh
        for (tier in listOf("Core", "Internet-facing")) {
            compose.onNodeWithText(tier, useUnmergedTree = true).performClick()
            Thread.sleep(1500)
            compose.waitForIdle()
        }
        val after = compose.onNodeWithText("Counted in posture").fetchSemanticsNode().boundsInRoot.top
        assertTrue("moved from $before to $after", kotlin.math.abs(before - after) < 4f)
        // another tab and back: the same asset, at the same place
        tab("Home")
        waitFor("Open findings")
        tab("Assets")
        waitFor("Counted in posture")
        val back = compose.onNodeWithText("Counted in posture").fetchSemanticsNode().boundsInRoot.top
        assertTrue("after a tab switch, moved from $before to $back", kotlin.math.abs(before - back) < 4f)
    }

    /** On a screen short enough to scroll Settings, checking for an update keeps the page where it was. */
    @Test
    fun settingsKeepsPlace() {
        val scenario = pairAt("w412dp-h560dp-port-night-xxhdpi", "short")
        waitFor("Open findings")
        tab("Settings")
        waitFor("This phone")
        compose.onAllNodes(androidx.compose.ui.test.hasScrollToNodeAction())[0].performScrollToNode(androidx.compose.ui.test.hasText("Remove this phone"))
        compose.waitForIdle()
        val s1 = compose.onNodeWithText("Remove this phone").fetchSemanticsNode().boundsInRoot.top
        val title1 = compose.onAllNodesWithText("Connections").fetchSemanticsNodes().size
        compose.onNodeWithText("Check").performClick()
        Thread.sleep(2000)
        compose.waitForIdle()
        shot("short-settings")
        val s2 = compose.onNodeWithText("Remove this phone").fetchSemanticsNode().boundsInRoot.top
        assertTrue("Settings moved from $s1 to $s2 (title nodes $title1)", kotlin.math.abs(s1 - s2) < 60f)
        // the screen built again from nothing (what a fold does) opens at the same place
        scenario.recreate()
        waitFor("Remove this phone")
        val s3 = compose.onNodeWithText("Remove this phone").fetchSemanticsNode().boundsInRoot.top
        assertTrue("after a rebuild, Settings moved from $s2 to $s3", kotlin.math.abs(s2 - s3) < 60f)
    }

    @Test
    fun light() {
        pairAt(LIGHT, "light")
        waitFor("Needs you")
        shot("light-home")
    }
}
