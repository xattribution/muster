package io.github.xattribution.muster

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

/** A real Muster with the demo data (demo_test.go), signed in as its owner. */
class TestServer : AutoCloseable {
    val dir: File = Files.createTempDirectory("muster-ui").toFile()
    private val state = File(dir, "state")
    val port = ServerSocket(0).use { it.localPort }
    val lan = "https://127.0.0.1:$port"
    private var proc: Process? = null
    val log = File(dir, "server.log")
    private val repo = File(System.getProperty("muster.repo") ?: "../..")

    private val cookies = mutableListOf<Cookie>()
    private val browser = insecure.newBuilder().cookieJar(object : CookieJar {
        override fun saveFromResponse(url: HttpUrl, cookies: List<Cookie>) {
            this@TestServer.cookies.removeAll { c -> cookies.any { it.name == c.name } }
            this@TestServer.cookies.addAll(cookies)
        }
        override fun loadForRequest(url: HttpUrl) = cookies.toList()
    }).build()

    fun web(path: String, form: Map<String, String>? = null): String {
        val b = Request.Builder().url(lan + path).header("Origin", lan)
        if (form != null) b.post(FormBody.Builder().apply { form.forEach { (k, v) -> add(k, v) } }.build())
        browser.newCall(b.build()).execute().use { r ->
            val t = r.body.string()
            check(r.isSuccessful) { "$path: ${r.code} $t" }
            return t
        }
    }

    fun pairingLink(): String = Regex("muster://pair\\?[^\"<]+").find(web("/settings/pair", emptyMap()))!!.value.replace("&amp;", "&")

    init {
        val seed = ProcessBuilder("go", "test", "-count=1", "-run", "TestSeedDemo", ".").directory(repo).redirectErrorStream(true)
        seed.environment()["SEED_DIR"] = state.absolutePath
        val sp = seed.start()
        val out = sp.inputStream.bufferedReader().readText()
        check(sp.waitFor() == 0) { "seeding failed: $out" }
        val pb = ProcessBuilder(binary.absolutePath)
        pb.environment().apply {
            put("MUSTER_STATE", state.absolutePath)
            put("MUSTER_BACKUPS", File(dir, "backups").absolutePath)
            put("MUSTER_ADDR", "127.0.0.1:$port")
            put("MUSTER_LAN_URL", lan)
        }
        pb.redirectErrorStream(true).redirectOutput(log)
        proc = pb.start()
        val deadline = System.currentTimeMillis() + 20_000
        while (System.currentTimeMillis() < deadline) {
            if (runCatching { insecure.newCall(Request.Builder().url("$lan/login").build()).execute().use { it.code < 500 } }.getOrDefault(false)) break
            Thread.sleep(100)
        }
        web("/login", mapOf("name" to "jared", "password" to "correct horse battery"))
    }

    override fun close() {
        proc?.destroy()
        proc?.waitFor(10, TimeUnit.SECONDS)
        dir.deleteRecursively()
    }

    companion object {
        val insecure: OkHttpClient by lazy {
            val tm = object : X509TrustManager {
                override fun checkClientTrusted(c: Array<X509Certificate>, a: String) {}
                override fun checkServerTrusted(c: Array<X509Certificate>, a: String) {}
                override fun getAcceptedIssuers() = arrayOf<X509Certificate>()
            }
            val ctx = SSLContext.getInstance("TLS").apply { init(null, arrayOf(tm), SecureRandom()) }
            OkHttpClient.Builder().sslSocketFactory(ctx.socketFactory, tm).hostnameVerifier { _, _ -> true }.proxy(java.net.Proxy.NO_PROXY).build()
        }

        val binary: File by lazy {
            val repo = File(System.getProperty("muster.repo") ?: "../..")
            val out = File(repo, "android/build/muster-ui-server")
            out.parentFile.mkdirs()
            val p = ProcessBuilder("go", "build", "-o", out.absolutePath, ".").directory(repo).redirectErrorStream(true).start()
            val log = p.inputStream.bufferedReader().readText()
            check(p.waitFor() == 0) { "go build failed: $log" }
            out
        }
    }
}
