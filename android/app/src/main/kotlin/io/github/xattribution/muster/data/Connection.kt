package io.github.xattribution.muster.data

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.os.Build
import io.github.xattribution.muster.BuildConfig
import io.github.xattribution.muster.core.AccountDisabledException
import io.github.xattribution.muster.core.MusterApi
import io.github.xattribution.muster.core.MusterChannel
import io.github.xattribution.muster.core.StaticRoutes
import io.github.xattribution.muster.core.MusterTls
import io.github.xattribution.muster.core.DeviceInfo
import io.github.xattribution.muster.core.DeviceKeys
import io.github.xattribution.muster.core.NotPairedException
import io.github.xattribution.muster.core.OkHttpTransport
import io.github.xattribution.muster.core.PairResult
import io.github.xattribution.muster.core.PairingLink
import io.github.xattribution.muster.core.Routes
import io.github.xattribution.muster.core.UnreachableException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.launch
import java.util.concurrent.atomic.AtomicBoolean
import kotlin.coroutines.cancellation.CancellationException

/** A bridge test: the first request opens a session (TLS and the channel handshake), the rest reuse it. */
data class TetherTest(val firstMs: Long, val requestMs: Long)

/** How the app is reaching Muster right now. */
sealed interface Link {
    data object Unknown : Link
    /** [tethered]: through Muster's tethersys bridge rather than one of its addresses. */
    data class Online(val atHome: Boolean, val base: String, val tethered: Boolean = false) : Link
    data class Offline(val message: String) : Link
    data class Disabled(val message: String) : Link
    data object Removed : Link
}

/**
 * Picks the address for the network the phone is on: the home address first on
 * Wi-Fi or Ethernet, the public one first elsewhere. Trying the home address
 * on a stranger's Wi-Fi is harmless: nothing reusable is ever sent, and a server
 * that isn't Muster can't answer the handshake. The tethersys forward, when
 * Muster offers one, comes last everywhere: it works from any network, but an
 * address of Muster's own is the shorter way when one answers.
 */
class NetworkRoutes(
    context: Context,
    private val paired: () -> Paired?,
    private val tether: () -> String? = { null },
    private val openTether: suspend () -> Unit = {},
    onChange: () -> Unit,
) : Routes {
    private val cm = context.getSystemService(ConnectivityManager::class.java)

    init {
        runCatching {
            cm.registerDefaultNetworkCallback(object : ConnectivityManager.NetworkCallback() {
                override fun onAvailable(network: Network) = onChange()
                override fun onLost(network: Network) = onChange()
            })
        }
    }

    fun onHomeNetwork(): Boolean {
        val caps = cm.getNetworkCapabilities(cm.activeNetwork) ?: return false
        return caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) || caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET)
    }

    fun unmetered(): Boolean {
        val caps = cm.getNetworkCapabilities(cm.activeNetwork) ?: return false
        return caps.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED)
    }

    override suspend fun prepare() {
        if (paired()?.preference != RoutePreference.HOME) openTether()
    }

    override fun candidates(): List<String> {
        val p = paired() ?: return emptyList()
        val home = p.home
        val away = p.away
        val t = tether()
        return when (p.preference) {
            RoutePreference.HOME -> listOfNotNull(home)
            RoutePreference.AWAY -> listOfNotNull(away, t)
            RoutePreference.AUTO -> {
                val caps = cm.getNetworkCapabilities(cm.activeNetwork)
                val vpn = caps?.hasTransport(NetworkCapabilities.TRANSPORT_VPN) == true
                when {
                    onHomeNetwork() -> listOfNotNull(home, away, t)
                    vpn -> listOfNotNull(away, home, t)
                    else -> listOfNotNull(away ?: home, t)
                }
            }
        }.distinct()
    }
}

class Connection(context: Context, private val device: DeviceStore, private val tether: Tether? = null) {
    private val transport = OkHttpTransport(MusterTls.client({ device.current?.info?.pins?.toSet().orEmpty() }))
    private val _status = MutableStateFlow<Link>(Link.Unknown)
    val status: StateFlow<Link> = _status
    private var cached: Pair<DeviceKeys, MusterApi>? = null
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val enrolling = AtomicBoolean(false)
    @Volatile private var lastEnroll = 0L

    /** Muster's tethersys bridge, while "Reach from anywhere" is on there. */
    private fun bridge(): String? = device.current?.info?.tether?.takeIf { it.isNotEmpty() }

    val routes = NetworkRoutes(
        context,
        paired = { device.current },
        tether = { bridge()?.let { tether?.openBase(it) } },
        openTether = { bridge()?.let { tether?.base(it) } },
    ) { synchronized(this) { cached?.second?.channel?.forgetRoute() } }

    /** The API for the paired server, or null when this phone isn't paired. */
    fun api(): MusterApi? = synchronized(this) {
        val p = device.current ?: return null
        cached?.takeIf { it.first === p.keys }?.second
            ?: MusterApi(MusterChannel(transport, routes, p.keys, onServerInfo = { device.updateInfo(it) })).also { cached = p.keys to it }
    }

    /** Runs [block] against Muster, keeping [status] current. */
    suspend fun <T> use(block: suspend (MusterApi) -> T): T {
        val api = api() ?: throw NotPairedException("This phone isn't paired with Muster.")
        try {
            val r = block(api)
            val base = api.channel.activeBase.orEmpty()
            _status.value = Link.Online(base.isNotEmpty() && base == device.current?.home, base, tether?.carries(base) == true)
            enroll(api)
            return r
        } catch (e: NotPairedException) {
            forget()
            throw e
        } catch (e: AccountDisabledException) {
            _status.value = Link.Disabled(e.message.orEmpty())
            throw e
        } catch (e: UnreachableException) {
            _status.value = Link.Offline(if (routes.candidates().isEmpty()) "No address to reach Muster from this network." else "Can't reach Muster right now.")
            throw e
        }
    }

    /**
     * Pairs with Muster's tethersys bridge in the background, once Muster says it
     * has one: an invite comes through the channel and is used right away. Tried
     * again at most every ten minutes if it fails.
     */
    private fun enroll(api: MusterApi) {
        val t = tether ?: return
        val id = bridge() ?: return
        if (!t.usable || t.openBase(id) != null) return
        val now = System.currentTimeMillis()
        if (now - lastEnroll < 600_000 || !enrolling.compareAndSet(false, true)) return
        lastEnroll = now
        scope.launch {
            try {
                if (!t.knows(id)) {
                    val inv = api.tetherInvite()
                    if (inv.id == id) t.join(inv.invite)
                }
                if (t.base(id) != null) lastEnroll = 0
            } catch (e: Exception) {
                if (e is CancellationException) throw e
                // never the invite itself: it is a credential
                android.util.Log.w(Tether.TAG, "joining Muster's bridge failed: ${e.javaClass.simpleName}: ${e.message}")
            } finally {
                enrolling.set(false)
            }
        }
    }

    /**
     * Talks to Muster through the bridge only, joining first if needed, and
     * returns how long the round trip took. This is what proves "Reach from
     * anywhere" works while the phone is at home.
     */
    suspend fun testTether(): TetherTest {
        val t = tether ?: throw IllegalStateException("Not on this phone")
        val id = bridge() ?: throw IllegalStateException("Reach from anywhere is off in Muster")
        val p = device.current ?: throw NotPairedException("This phone isn't paired with Muster.")
        if (!t.usable) throw IllegalStateException("Not on this phone")
        if (!t.knows(id)) {
            val inv = (api() ?: throw NotPairedException("This phone isn't paired with Muster.")).tetherInvite()
            if (inv.id != id || t.join(inv.invite) == null) throw IllegalStateException("Couldn't join Muster's bridge")
        }
        val base = t.base(id) ?: throw IllegalStateException("Muster's bridge didn't answer within 30 seconds")
        val api = MusterApi(MusterChannel(transport, StaticRoutes(listOf(base)), p.keys))
        var start = System.currentTimeMillis()
        api.me()
        val first = System.currentTimeMillis() - start
        // what each request costs once a session is open, which is what using the app feels like
        val after = (1..5).map {
            start = System.currentTimeMillis()
            api.me()
            System.currentTimeMillis() - start
        }.sorted()
        return TetherTest(first, after[after.size / 2])
    }

    suspend fun pair(link: PairingLink, name: String): PairResult {
        val tr = OkHttpTransport(MusterTls.client({ setOfNotNull(link.pin) }))
        val res = MusterChannel.pair(tr, link, DeviceInfo(name.ifBlank { Build.MODEL }, "android", "${Build.MANUFACTURER} ${Build.MODEL}".trim(), BuildConfig.VERSION_NAME))
        synchronized(this) { cached = null }
        device.save(res)
        _status.value = Link.Unknown
        return res
    }

    /** Removes this phone from Muster (best effort) and forgets the keys. */
    suspend fun unpair() {
        runCatching { api()?.unpair() }
        forget()
    }

    private fun forget() {
        synchronized(this) { cached = null }
        bridge()?.let { id -> tether?.let { t -> scope.launch { t.forget(id) } } }
        device.clear()
        _status.value = Link.Removed
    }
}
