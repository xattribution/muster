package io.github.xattribution.muster.core

import okhttp3.Cookie
import okhttp3.CookieJar
import okhttp3.FormBody
import okhttp3.HttpUrl
import okhttp3.OkHttpClient
import okhttp3.Request
import java.io.File
import java.net.ServerSocket
import java.nio.file.Files
import java.security.SecureRandom
import java.security.cert.X509Certificate
import java.util.concurrent.TimeUnit
import javax.net.ssl.SSLContext
import javax.net.ssl.X509TrustManager

/**
 * A real Muster server for interop tests, built from the Go code in the repo, on
 * loopback with a temporary state folder, signed in as its owner.
 */
class TestServer : AutoCloseable {
    val dir: File = Files.createTempDirectory("muster-test").toFile()
    private val state = File(dir, "state")
    val port = freePort()
    val lan = "https://127.0.0.1:$port"
    private var proc: Process? = null
    private val log = File(dir, "server.log")

    fun start() {
        val pb = ProcessBuilder(binary.absolutePath)
        pb.environment().apply {
            put("MUSTER_STATE", state.absolutePath)
            put("MUSTER_BACKUPS", File(dir, "backups").absolutePath)
            put("MUSTER_ADDR", "127.0.0.1:$port")
            put("MUSTER_LAN_URL", lan)
        }
        pb.redirectErrorStream(true).redirectOutput(ProcessBuilder.Redirect.appendTo(log))
        proc = pb.start()
        val deadline = System.currentTimeMillis() + 20_000
        while (System.currentTimeMillis() < deadline) {
            val ok = runCatching { insecure.newCall(Request.Builder().url("$lan/login").build()).execute().use { it.code < 500 } }.getOrDefault(false)
            if (ok) return
            Thread.sleep(100)
        }
        error("server didn't start: " + log.readText())
    }

    /** Publishes [apk] as the phone app, the way `muster app publish` does on the server. */
    fun publishApp(apk: File, version: String, code: Long) {
        val pb = ProcessBuilder(binary.absolutePath, "app", "publish", apk.absolutePath, version, code.toString())
        pb.environment()["MUSTER_STATE"] = state.absolutePath
        val p = pb.redirectErrorStream(true).start()
        val out = p.inputStream.bufferedReader().readText()
        check(p.waitFor() == 0) { out }
    }

    fun stop() {
        proc?.destroy()
        proc?.waitFor(10, TimeUnit.SECONDS)
        proc = null
    }

    fun restart() {
        stop()
        start()
    }

    private val cookies = mutableListOf<Cookie>()
    private val browser = insecure.newBuilder().cookieJar(object : CookieJar {
        override fun saveFromResponse(url: HttpUrl, cookies: List<Cookie>) {
            this@TestServer.cookies.removeAll { c -> cookies.any { it.name == c.name } }
            this@TestServer.cookies.addAll(cookies)
        }
        override fun loadForRequest(url: HttpUrl) = cookies.toList()
    }).build()

    /** A web form post or page load as the signed-in owner; returns the final page. */
    fun web(path: String, form: Map<String, String>? = null): String {
        val b = Request.Builder().url(lan + path).header("Origin", lan)
        if (form != null) b.post(FormBody.Builder().apply { form.forEach { (k, v) -> add(k, v) } }.build())
        browser.newCall(b.build()).execute().use { r ->
            val t = r.body.string()
            check(r.isSuccessful) { "$path: ${r.code} $t" }
            return t
        }
    }

    /** A fresh pairing link from Settings. */
    fun pairingLink(): String = Regex("muster://pair\\?[^\"<]+").find(web("/settings/pair", emptyMap()))!!.value.replace("&amp;", "&")

    /** The id of the paired phone named [name], from the Settings page. */
    fun deviceId(name: String): String {
        val page = web("/settings")
        val at = page.indexOf(">$name<")
        check(at >= 0) { "no phone named $name" }
        return Regex("/settings/devices/([0-9a-f]+)/remove").find(page, at)!!.groupValues[1]
    }

    init {
        start()
        val key = Regex("setup key (\\S+)").find(log.readText())!!.groupValues[1]
        web("/setup", mapOf("key" to key, "name" to "owner", "password" to "correct horse battery", "password2" to "correct horse battery"))
    }

    override fun close() {
        stop()
        dir.deleteRecursively()
    }

    companion object {
        private fun freePort() = ServerSocket(0).use { it.localPort }

        /** Loopback only: the harness itself doesn't check certificates. */
        val insecure: OkHttpClient by lazy {
            val tm = object : X509TrustManager {
                override fun checkClientTrusted(c: Array<X509Certificate>, a: String) {}
                override fun checkServerTrusted(c: Array<X509Certificate>, a: String) {}
                override fun getAcceptedIssuers() = arrayOf<X509Certificate>()
            }
            val ctx = SSLContext.getInstance("TLS").apply { init(null, arrayOf(tm), SecureRandom()) }
            OkHttpClient.Builder().sslSocketFactory(ctx.socketFactory, tm).hostnameVerifier { _, _ -> true }
                .proxy(java.net.Proxy.NO_PROXY).build()
        }

        /** The Go server, built once per test run. */
        val binary: File by lazy {
            val repo = File(System.getProperty("muster.repo") ?: "../..")
            val out = File(repo, "android/build/muster-test-server")
            out.parentFile.mkdirs()
            val p = ProcessBuilder("go", "build", "-o", out.absolutePath, ".").directory(repo).redirectErrorStream(true).start()
            val log = p.inputStream.bufferedReader().readText()
            check(p.waitFor() == 0) { "go build failed: $log" }
            out
        }
    }
}
