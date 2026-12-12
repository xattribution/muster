package io.github.xattribution.muster.core

import kotlinx.coroutines.withContext
import kotlinx.serialization.KSerializer
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.builtins.MapSerializer
import kotlinx.serialization.builtins.serializer
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

// The shapes of Muster's tools (ops.go), as they come back over the channel.

@Serializable
data class AssetView(
    val name: String,
    val kind: String = "",
    val label: String = "",
    val tier: String = "",
    val parent: String = "",
    @SerialName("last_seen") val lastSeen: String = "",
    val state: String = "",
    val credit: Double = 0.0,
    val why: String = "",
    @SerialName("points_lost") val pointsLost: Double = 0.0,
    @SerialName("maintenance_until") val maintenanceUntil: String = "",
    val counted: Boolean = true,
)

@Serializable
data class MusterDay(val day: String, val posture: Double)

@Serializable
data class Posture(
    val posture: Double = 0.0,
    val at: String = "",
    @SerialName("in_policy") val inPolicy: Int = 0,
    @SerialName("out_of_policy") val outOfPolicy: Int = 0,
    @SerialName("not_answering") val notAnswering: Int = 0,
    @SerialName("in_maintenance") val inMaintenance: Int = 0,
    @SerialName("next_muster") val nextMuster: String = "",
    val assets: List<AssetView> = emptyList(),
    val musters: List<MusterDay> = emptyList(),
)

@Serializable
data class Finding(
    val id: Long,
    val asset: String,
    val key: String = "",
    val category: String = "",
    val severity: String = "",
    val title: String = "",
    val detail: String = "",
    @SerialName("fix_released") val fixReleased: String = "",
    val opened: String = "",
    val due: String = "",
    val overdue: Boolean = false,
    val closed: String = "",
    @SerialName("risk_accepted_until") val riskAcceptedUntil: String = "",
    @SerialName("risk_reason") val riskReason: String = "",
)

@Serializable
data class Disk(val mount: String, val fs: String = "", @SerialName("size_kb") val sizeKb: Long = 0, @SerialName("used_kb") val usedKb: Long = 0) {
    val pct: Double get() = if (sizeKb > 0) usedKb * 100.0 / sizeKb else 0.0
}

@Serializable
data class Container(val name: String, val image: String = "", val state: String = "", val status: String = "", val ports: String = "", val version: String = "")

/** A Portainer stack's containers, on the stack's asset. */
@Serializable
data class StackFacts(val host: String = "", val portainer: String = "", val containers: List<Container> = emptyList())

/** Whether a container's registry has a newer image: available, current or unknown. */
@Serializable
data class ImageStatus(val asset: String = "", val container: String = "", val image: String = "", val status: String = "", val why: String = "", val checked: String = "", val current: String = "", val latest: String = "")

@Serializable
data class UpdateCheck(val checked: Int = 0, val updates: Int = 0, val containers: List<ImageStatus> = emptyList())

@Serializable
data class HostSession(val user: String, val tty: String = "", val since: String = "", val from: String = "")

@Serializable
data class HostLogin(val user: String, val from: String = "", val `when`: String = "")

@Serializable
data class Listener(val proto: String = "", val addr: String = "", val port: String = "", val proc: String = "")

@Serializable
data class HostFacts(
    val os: String = "",
    @SerialName("kernel_running") val kernelRunning: String = "",
    @SerialName("kernel_installed") val kernelInstalled: String = "",
    val uptime: Long = 0,
    val unattended: Boolean = false,
    val pending: Int = 0,
    val security: List<String> = emptyList(),
    val load: List<Double> = emptyList(),
    val cpus: Int = 0,
    @SerialName("mem_total") val memTotal: Long = 0,
    @SerialName("mem_used") val memUsed: Long = 0,
    val disks: List<Disk> = emptyList(),
    @SerialName("services_running") val servicesRunning: Int = 0,
    @SerialName("services_failed") val servicesFailed: List<String> = emptyList(),
    val containers: List<Container> = emptyList(),
    val sessions: List<HostSession> = emptyList(),
    val logins: List<HostLogin> = emptyList(),
    val listeners: List<Listener> = emptyList(),
    val gpu: String = "",
) {
    val cpuPct: Double get() = if (cpus > 0 && load.size == 3) minOf(100.0, load[1] * 100 / cpus) else 0.0
    val memPct: Double get() = if (memTotal > 0) memUsed * 100.0 / memTotal else 0.0
}

@Serializable
data class GuestFacts(
    val vmid: Int = 0,
    val node: String = "",
    val type: String = "",
    @SerialName("last_backup") val lastBackup: Long = 0,
    val backups: Int = 0,
    @SerialName("cpu_pct") val cpuPct: Double = 0.0,
    val cores: Double = 0.0,
    @SerialName("mem_pct") val memPct: Double = 0.0,
    @SerialName("max_mem") val maxMem: Long = 0,
    val uptime: Long = 0,
)

@Serializable
data class WikiFacts(val path: String = "", val role: String = "", val summary: String = "", val ip: String = "", val status: String = "", val updated: String = "")

@Serializable
data class FactEnvelope(val at: String = "", val data: JsonElement? = null)

@Serializable
data class AssetDetail(
    val asset: AssetView,
    @SerialName("open_findings") val openFindings: List<Finding> = emptyList(),
    @SerialName("recently_closed") val recentlyClosed: List<Finding> = emptyList(),
    val facts: Map<String, FactEnvelope> = emptyMap(),
    /** "terminal" for a host the Console reaches, "desktop" for a Proxmox screen, else "". */
    val console: String = "",
    /** Why an SSH host has no terminal yet, and its address, to set it up by signing in. */
    @SerialName("console_why") val consoleWhy: String = "",
    @SerialName("ssh_address") val sshAddress: String = "",
) {
    val stack: StackFacts? get() = fact("portainer", StackFacts.serializer())
    val images: Map<String, ImageStatus> get() = fact("images", MapSerializer(String.serializer(), ImageStatus.serializer())).orEmpty()
    val host: HostFacts? get() = fact("ssh", HostFacts.serializer())
    val guest: GuestFacts? get() = fact("proxmox", GuestFacts.serializer())
    val wiki: WikiFacts? get() = fact("wiki", WikiFacts.serializer())

    private fun <T> fact(src: String, ser: KSerializer<T>): T? =
        facts[src]?.data?.let { runCatching { json.decodeFromJsonElement(ser, it) }.getOrNull() }
}

@Serializable
data class GlanceHost(
    val asset: String,
    val state: String = "",
    @SerialName("cpu_pct") val cpuPct: Double? = null,
    @SerialName("memory_pct") val memoryPct: Double? = null,
    val memory: String = "",
    @SerialName("fullest_disk") val fullestDisk: String = "",
    @SerialName("fullest_disk_pct") val fullestDiskPct: Double? = null,
    @SerialName("containers_running") val containersRunning: String = "",
    val sessions: Int = 0,
    @SerialName("failed_services") val failedServices: Int = 0,
    val listeners: Int = 0,
    val uptime: String = "",
    val gpu: String = "",
)

@Serializable
data class GlanceSession(val asset: String, val user: String, val from: String = "", val since: String = "")

@Serializable
data class GlanceFailed(val asset: String, val unit: String)

@Serializable
data class Glance(
    val hosts: List<GlanceHost> = emptyList(),
    val sessions: List<GlanceSession> = emptyList(),
    @SerialName("failed_services") val failedServices: List<GlanceFailed> = emptyList(),
    val served: Map<String, List<String>> = emptyMap(),
)

@Serializable
data class DashBusy(val asset: String, @SerialName("cpu_pct") val cpu: Double = 0.0, @SerialName("memory_pct") val memory: Double = 0.0, @SerialName("disk_pct") val disk: Double = 0.0, val top: String = "")

@Serializable
data class DashDue(val asset: String, val title: String = "", val due: String = "", val overdue: Boolean = false, val severity: String = "")

@Serializable
data class Dashboard(
    val posture: Double = 0.0,
    @SerialName("in_policy") val inPolicy: Int = 0,
    @SerialName("out_of_policy") val outOfPolicy: Int = 0,
    @SerialName("not_answering") val notAnswering: Int = 0,
    @SerialName("in_maintenance") val inMaintenance: Int = 0,
    @SerialName("next_muster") val nextMuster: String = "",
    val musters: List<MusterDay> = emptyList(),
    val overdue: Int = 0,
    @SerialName("due_soon") val dueSoon: Int = 0,
    val open: Int = 0,
    @SerialName("security_updates") val securityUpdates: Int = 0,
    @SerialName("other_updates") val otherUpdates: Int = 0,
    @SerialName("image_updates") val imageUpdates: Int = 0,
    val hosts: Int = 0,
    @SerialName("containers_running") val containersRunning: Int = 0,
    val containers: Int = 0,
    val review: Int = 0,
    val flagged: Int = 0,
    val sources: Int = 0,
    @SerialName("failing_sources") val failingSources: List<String> = emptyList(),
    val busiest: List<DashBusy> = emptyList(),
    @SerialName("coming_up") val comingUp: List<DashDue> = emptyList(),
)

@Serializable
data class PkgFact(val name: String, val from: String = "", val to: String = "", val security: Boolean = false)

/** One thing waiting to be updated, in the order Muster runs them. */
@Serializable
data class UpdateItem(
    val order: Int = 0,
    val asset: String,
    val kind: String = "",
    val target: String = "",
    val host: String = "",
    val current: String = "",
    val available: String = "",
    val count: Int = 0,
    val security: Int = 0,
    val packages: List<PkgFact> = emptyList(),
    val items: List<String> = emptyList(),
    val undo: String = "",
    val can: Boolean = false,
    val why: String = "",
    val note: String = "",
    /** A host to set up again before Muster may update this: its address. */
    @SerialName("setup_address") val setupAddress: String = "",
)

/** One update or rollback in the history. */
@Serializable
data class UpdateAction(
    val id: Long,
    val run: Long = 0,
    val started: String = "",
    val finished: String = "",
    val source: String = "",
    val asset: String = "",
    val kind: String = "",
    val target: String = "",
    val state: String = "",
    val detail: String = "",
    val old: String = "",
    val new: String = "",
    @SerialName("can_undo") val canUndo: Boolean = false,
    val log: String = "",
    val of: Long = 0,
)

@Serializable
data class UpdateRun(val run: Long = 0, val current: Long = 0, val steps: List<UpdateAction> = emptyList())

@Serializable
data class UpdatesView(
    val waiting: List<UpdateItem> = emptyList(),
    val can: Int = 0,
    val running: UpdateRun? = null,
    val recent: List<UpdateAction> = emptyList(),
)

/** Something listening: a host's port, or a port a container publishes. */
@Serializable
data class Socket(
    val asset: String,
    val proto: String = "",
    val port: Int = 0,
    val address: String = "",
    val reach: String = "",
    val service: String = "",
    val container: String = "",
    val image: String = "",
    val target: Int = 0,
)

@Serializable
data class ReviewItem(
    val id: Long,
    val asset: String,
    val kind: String = "",
    val key: String = "",
    val title: String = "",
    val seen: String = "",
    val flagged: Boolean = false,
    val note: String = "",
    val detail: String = "",
    @SerialName("ai_prompt") val aiPrompt: String = "",
)

@Serializable
data class HostAdded(
    val name: String = "",
    val system: String = "",
    val via: String = "",
    @SerialName("console_account") val console: String = "",
    val checked: Boolean = false,
    val check: String = "",
    val steps: List<String> = emptyList(),
)

@Serializable
data class ConsoleOpened(val session: String = "", val viewer: String = "", val kind: String = "", val account: String = "", val url: String = "")

@Serializable
data class ConsoleChunk(val data: String? = null, val next: Long = 0, val reset: Boolean = false, val role: String = "", val closed: Boolean = false, val why: String = "")

@Serializable
data class ConnectionView(
    val name: String,
    val kind: String = "",
    val target: String = "",
    val tier: String = "",
    @SerialName("last_run") val lastRun: String = "",
    @SerialName("last_ok") val lastOk: String = "",
    @SerialName("last_error") val lastError: String = "",
)

@Serializable
data class TetherInvite(val id: String, val invite: String)

@Serializable
data class AppRelease(val version: String = "", val code: Long = 0, val sha256: String = "", val size: Long = 0)

class MusterApiException(val status: Int, message: String) : Exception(message)

/** Muster's tool catalog, called through the end-to-end encrypted channel. */
class MusterApi(val channel: MusterChannel) {
    suspend fun posture(): Posture = tool("posture", Posture.serializer())
    suspend fun assets(): List<AssetView> = tool("list_assets", ListSerializer(AssetView.serializer()))
    suspend fun asset(name: String): AssetDetail = tool("get_asset", AssetDetail.serializer(), buildJsonObject { put("asset", name) })
    suspend fun findings(): List<Finding> = tool("list_findings", ListSerializer(Finding.serializer()))
    suspend fun glance(): Glance = tool("glance", Glance.serializer())
    suspend fun review(): List<ReviewItem> = tool("list_review", ListSerializer(ReviewItem.serializer()))
    suspend fun dashboard(): Dashboard = tool("dashboard", Dashboard.serializer())
    suspend fun network(): List<Socket> = tool("network", ListSerializer(Socket.serializer()))
    /** The map graph as JSON, handed to the map drawing as it is. */
    suspend fun map(): JsonObject = tool("map", JsonObject.serializer())
    suspend fun updates(): UpdatesView = tool("updates", UpdatesView.serializer())
    suspend fun update(all: Boolean = false, asset: String = "", kind: String = "", target: String = "") =
        change("update", buildJsonObject { if (all) put("all", true); if (asset.isNotBlank()) put("asset", asset); if (kind.isNotBlank()) put("kind", kind); if (target.isNotBlank()) put("target", target) })
    suspend fun rollback(actionId: Long) = change("rollback", buildJsonObject { put("action_id", actionId) })
    suspend fun checkUpdates(asset: String = "", container: String = ""): UpdateCheck =
        send("/api/v1/check_updates", buildJsonObject { if (asset.isNotBlank()) put("asset", asset); if (container.isNotBlank()) put("container", container) }, UpdateCheck.serializer())
    suspend fun connections(): List<ConnectionView> = tool("list_connections", ListSerializer(ConnectionView.serializer()))

    suspend fun setTier(asset: String, tier: String) = change("set_tier", buildJsonObject { put("asset", asset); put("tier", tier) })
    suspend fun setMaintenance(asset: String, days: Int, note: String = "") = change("set_maintenance", buildJsonObject { put("asset", asset); put("days", days); put("note", note) })
    suspend fun setCounted(asset: String, counted: Boolean) = change("set_counted", buildJsonObject { put("asset", asset); put("counted", counted) })
    suspend fun acceptRisk(findingId: Long, days: Int, reason: String) = change("accept_risk", buildJsonObject { put("finding_id", findingId); put("days", days); put("reason", reason) })
    suspend fun acceptReview(id: Long) = change("accept_review", buildJsonObject { put("id", id) })
    suspend fun runConnection(name: String) = change("run_connection", buildJsonObject { put("name", name) })
    suspend fun takeMuster() = change("take_muster", buildJsonObject {})
    suspend fun decideReview(id: Long, decision: String, note: String) = change("decide_review", buildJsonObject { put("id", id); put("decision", decision); put("note", note) })
    suspend fun addHost(address: String, port: Int, user: String, password: String, name: String, tier: String): HostAdded =
        send("/api/v1/add_host", buildJsonObject { put("address", address); put("port", port); put("user", user); put("password", password); put("name", name); put("tier", tier) }, HostAdded.serializer())

    suspend fun consoleOpen(asset: String): ConsoleOpened = send("/api/v1/console_open", buildJsonObject { put("asset", asset); put("attach", true) }, ConsoleOpened.serializer())
    suspend fun consoleRead(session: String, viewer: String, since: Long): ConsoleChunk =
        send("/api/v1/console_read", buildJsonObject { put("session", session); put("viewer", viewer); put("since", since); put("wait_ms", 20000) }, ConsoleChunk.serializer())
    suspend fun consoleWrite(session: String, viewer: String, data: String) =
        change("console_write", buildJsonObject { put("session", session); put("viewer", viewer); put("data", data) })
    suspend fun consoleResize(session: String, viewer: String, cols: Int, rows: Int) =
        change("console_write", buildJsonObject { put("session", session); put("viewer", viewer); put("cols", cols); put("rows", rows) })
    suspend fun consoleDetach(session: String, viewer: String) =
        change("console_write", buildJsonObject { put("session", session); put("viewer", viewer); put("close", true) })
    suspend fun consoleEnd(session: String) = change("console_end", buildJsonObject { put("session", session) })

    suspend fun me(): ServerInfo = get("/api/device/me", ServerInfo.serializer())
    suspend fun unpair() { send("/api/device/unpair", null, MapSerializer(String.serializer(), JsonElement.serializer())) }
    suspend fun tetherInvite(): TetherInvite = send("/api/device/tether", null, TetherInvite.serializer())

    /** The phone app this Muster serves, or null when none is published there. */
    suspend fun appLatest(): AppRelease? = try {
        get("/api/app/latest", AppRelease.serializer())
    } catch (e: MusterApiException) {
        if (e.status == 404) null else throw e
    }

    /**
     * Streams the published APK from byte [from] on. [open] gets whether Muster
     * sent just the rest (true) or the whole file (false, so the caller starts
     * the file over) and returns where the bytes go; [progress] gets the bytes
     * written in this call. [build] (the release's SHA-256) makes sure a resume
     * never mixes two builds.
     */
    suspend fun downloadApp(from: Long = 0, build: String = "", open: (Boolean) -> okio.Sink, progress: (Long) -> Unit = {}) = withContext(ioDispatcher) {
        val headers = if (from > 0) mapOf("Range" to "bytes=$from-") else emptyMap()
        channel.call("GET", "/api/app/apk", headers).use { r ->
            if (!r.ok) throw MusterApiException(r.status, "Muster answered ${r.status}.")
            if (build.isNotEmpty() && r.header("X-Muster-SHA256")?.equals(build, ignoreCase = true) == false) {
                throw MusterApiException(409, "Muster published a newer build meanwhile.")
            }
            open(from > 0 && r.status == 206).use { sink ->
                val buf = okio.Buffer()
                var total = 0L
                while (true) {
                    val n = r.body.read(buf, 64 * 1024)
                    if (n == -1L) break
                    total += n
                    sink.write(buf, n)
                    sink.flush()
                    progress(total)
                }
            }
        }
    }

    private suspend fun <T> tool(name: String, ser: KSerializer<T>, args: JsonObject? = null): T =
        if (args == null) get("/api/v1/$name", ser) else send("/api/v1/$name", args, ser)

    private suspend fun change(name: String, args: JsonObject): JsonElement = send("/api/v1/$name", args, JsonElement.serializer())

    private suspend fun <T> get(path: String, ser: KSerializer<T>): T = withContext(ioDispatcher) { decode(channel.call("GET", path), ser) }

    private suspend fun <T> send(path: String, body: JsonObject?, ser: KSerializer<T>): T = withContext(ioDispatcher) {
        decode(channel.call("POST", path, body = RequestBody.json(body?.toString() ?: "{}")), ser)
    }

    private fun <T> decode(r: Response, ser: KSerializer<T>): T {
        val text = r.text()
        if (!r.ok) throw MusterApiException(r.status, errorText(text.encodeToByteArray(), "Muster answered ${r.status}."))
        return json.decodeFromString(ser, text)
    }
}
