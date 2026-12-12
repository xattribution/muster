package io.github.xattribution.muster

import android.app.Application
import android.os.Build
import io.github.xattribution.muster.data.Connection
import io.github.xattribution.muster.data.DeviceStore
import io.github.xattribution.muster.data.KeyWrapper
import io.github.xattribution.muster.data.Tether
import io.github.xattribution.muster.data.Updater

/** The app's long-lived pieces, made once per process. */
class AppGraph(val app: Application, keyWrapper: (String) -> KeyWrapper) {
    val device = DeviceStore(app, keyWrapper("muster-device-key"))
    val tether = Tether(app.filesDir.resolve("tether"), { device.current?.info?.deviceName?.ifBlank { null } ?: Build.MODEL },
        server = { device.current?.info?.tetherServer })
    val connection = Connection(app, device, tether)
    val updater = Updater(app, connection)
    /** The last answer each screen loaded, so a screen comes back (a tab switch, a fold) with its data and its place. */
    val loads = java.util.concurrent.ConcurrentHashMap<String, Pair<Long, Any?>>()
    /** Each page's scroll position (first item, offset), by page. */
    val places = java.util.concurrent.ConcurrentHashMap<String, Pair<Int, Int>>()
    /** The asset whose terminal is open, full screen, or null. */
    val console = kotlinx.coroutines.flow.MutableStateFlow<String?>(null)
}
