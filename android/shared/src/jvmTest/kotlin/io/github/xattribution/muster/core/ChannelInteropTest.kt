package io.github.xattribution.muster.core

import kotlinx.coroutines.runBlocking
import okio.Buffer
import okio.buffer
import okio.source
import org.junit.AfterClass
import org.junit.BeforeClass
import java.io.File
import java.security.MessageDigest
import kotlin.test.Test
import kotlin.test.assertContentEquals
import kotlin.test.assertEquals
import kotlin.test.assertFailsWith
import kotlin.test.assertTrue

/** The Kotlin client against the real Go server: the two must agree byte for byte. */
class ChannelInteropTest {
    companion object {
        lateinit var server: TestServer

        @BeforeClass @JvmStatic
        fun up() {
            server = TestServer()
        }

        @AfterClass @JvmStatic
        fun down() = server.close()
    }

    private fun transport(pins: Set<String>) = OkHttpTransport(MusterTls.client({ pins }))

    private fun pair(name: String = "Test Phone"): Pair<PairResult, PairingLink> = runBlocking {
        val link = PairingLink.parse(server.pairingLink())
        val res = MusterChannel.pair(transport(setOfNotNull(link.pin)), link, DeviceInfo(name, "android", "Fold 7", "1.0"))
        res to link
    }

    private fun api(keys: DeviceKeys, pins: Set<String>, routes: Routes = StaticRoutes(listOf(server.lan))) =
        MusterApi(MusterChannel(transport(pins), routes, keys))

    @Test
    fun pairAndCallTools() = runBlocking {
        val (res, link) = pair()
        assertEquals(server.lan, res.server.lan)
        assertEquals(link.pin, res.server.pins.first())
        val api = api(res.keys, res.server.pins.toSet())
        val p = api.posture()
        assertEquals(0, p.inPolicy)
        assertTrue(api.connections().isEmpty())
        assertTrue(api.glance().hosts.isEmpty())
        assertEquals("Test Phone", api.me().deviceName)
        assertTrue(server.web("/settings").contains("Fold 7"))
        // a write tool runs with full access, and its errors come back as messages
        val e = assertFailsWith<MusterApiException> { api.setTier("nothing", "internet") }
        assertEquals(400, e.status)
        assertTrue(e.message!!.contains("no asset"), e.message)
        // the code works once
        val again = assertFailsWith<ChannelException> {
            MusterChannel.pair(transport(setOfNotNull(link.pin)), link, DeviceInfo("x", "android"))
        }
        assertTrue(again.message!!.contains("already used"), again.message)
    }

    /** The app download resumes from where it stopped, and a full answer starts the file over. */
    @Test
    fun appDownloadResumes() = runBlocking {
        val (res, _) = pair()
        val api = api(res.keys, res.server.pins.toSet())
        val bytes = ByteArray(300_000) { (it * 7 % 251).toByte() }
        val apk = File(server.dir, "fake.apk").apply { writeBytes(bytes) }
        server.publishApp(apk, "9.9.9", 9_009_009)
        val rel = api.appLatest()!!
        assertEquals(bytes.size.toLong(), rel.size)
        // the first 100 kB, then the rest with a range
        val got = java.io.ByteArrayOutputStream()
        got.write(bytes, 0, 100_000)
        var resumed: Boolean? = null
        val sink = object : okio.ForwardingSink(okio.blackholeSink()) {
            override fun write(source: okio.Buffer, byteCount: Long) = got.write(source.readByteArray(byteCount))
        }
        api.downloadApp(100_000, rel.sha256, open = { rest -> resumed = rest; sink })
        assertEquals(true, resumed)
        assertTrue(bytes.contentEquals(got.toByteArray()), "resumed bytes differ")
        // another build's hash refuses to resume
        val e = assertFailsWith<MusterApiException> { api.downloadApp(10, "00".repeat(32), open = { okio.blackholeSink() }) }
        assertEquals(409, e.status)
    }

    @Test
    fun handshakeRacesAddressesOnANewNetwork() = runBlocking {
        val (res, _) = pair()
        // the home address on a stranger's network: something that takes the
        // connection and never answers, and a web server that isn't Muster
        val silent = java.net.ServerSocket(0)
        val held = mutableListOf<java.net.Socket>()
        Thread { runCatching { while (true) held += silent.accept() } }.apply { isDaemon = true }.start()
        val notMuster = com.sun.net.httpserver.HttpServer.create(java.net.InetSocketAddress("127.0.0.1", 0), 0).apply {
            createContext("/") { it.sendResponseHeaders(404, -1); it.close() }
            start()
        }
        try {
            val routes = StaticRoutes(listOf("https://127.0.0.1:${silent.localPort}", "http://127.0.0.1:${notMuster.address.port}", server.lan))
            val api = api(res.keys, res.server.pins.toSet(), routes)
            val t0 = System.nanoTime()
            assertTrue(api.posture().at.isNotEmpty())
            val ms = (System.nanoTime() - t0) / 1_000_000
            // two staggers, not a connect or read timeout
            assertTrue(ms < 3_000, "took $ms ms")
            assertEquals(server.lan, api.channel.activeBase)
        } finally {
            notMuster.stop(0)
            held.forEach { it.close() }
            silent.close()
        }
    }

    @Test
    fun sessionSurvivesServerRestart() = runBlocking {
        val (res, _) = pair()
        val api = api(res.keys, res.server.pins.toSet())
        api.posture()
        server.restart() // every session is gone; the app handshakes again on its own
        assertTrue(api.posture().at.isNotEmpty())
    }

    @Test
    fun fallsBackToTheOtherAddress() = runBlocking {
        val (res, _) = pair()
        val dead = "https://127.0.0.1:1"
        val seen = mutableListOf<String>()
        val routes = object : Routes {
            override fun candidates() = listOf(dead, server.lan)
            override fun succeeded(base: String) { seen += "ok $base" }
            override fun failed(base: String) { seen += "fail $base" }
        }
        val api = api(res.keys, res.server.pins.toSet(), routes)
        assertTrue(api.posture().at.isNotEmpty())
        assertEquals(listOf("fail $dead", "ok ${server.lan}"), seen.take(2))
    }

    @Test
    fun unpinnedSelfSignedCertificateIsRefused() = runBlocking {
        val (res, _) = pair()
        val api = api(res.keys, emptySet())
        assertFailsWith<UnreachableException> { api.posture() }
        Unit
    }

    @Test
    fun aFakeServerCantFinishTheHandshake() = runBlocking {
        val (res, _) = pair()
        // something that answers like Muster but doesn't hold the device key
        val fake = object : Transport {
            override suspend fun post(url: String, body: OutgoingBody): IncomingResponse {
                val reply = Buffer().write(byteArrayOf(1)).write(Crypto.random(Wire.ID + Wire.NONCE))
                    .write(fakeCiphertext()).write(Crypto.kemOffer().x25519Public).writeLong(nowSeconds() + 3600).write(Crypto.random(200))
                return IncomingResponse(200, reply) {}
            }
        }
        val ch = MusterChannel(fake, StaticRoutes(listOf("https://evil.example")), res.keys)
        val e = assertFailsWith<ChannelException> { ch.call("GET", "/api/v1/posture") }
        assertTrue(e.message!!.contains("couldn't prove"), e.message)
    }

    private fun fakeCiphertext(): ByteArray = Crypto.random(Wire.CT)

    @Test
    fun aRevokedPhoneIsTold() = runBlocking {
        val (res, _) = pair("Doomed")
        val api = api(res.keys, res.server.pins.toSet())
        api.posture()
        server.web("/settings/devices/${server.deviceId("Doomed")}/remove", emptyMap())
        assertFailsWith<NotPairedException> { api.posture() }
        Unit
    }

    @Test
    fun segmentsMatchTheServer() {
        // lengths around segment boundaries round-trip, and sealedLength predicts the size
        for (n in listOf(0, 1, Wire.SEG_MAX - 1, Wire.SEG_MAX, Wire.SEG_MAX + 1, 3 * Wire.SEG_MAX + 7)) {
            val key = Crypto.random(32)
            val head = Crypto.random(Wire.TUNNEL_HEAD)
            val out = Buffer()
            val w = SegmentWriter(out, key, head).buffer()
            val data = Crypto.random(n)
            w.write(data)
            w.close()
            assertEquals(sealedLength(n.toLong()) - Wire.TUNNEL_HEAD, out.size, "size for $n")
            val back = SegmentReader(out, key, head).buffer().readByteArray()
            assertContentEquals(data, back)
        }
        val key = Crypto.random(32)
        val out = Buffer()
        SegmentWriter(out, key, byteArrayOf(1)).buffer().apply { write(Crypto.random(Wire.SEG_MAX * 2)); close() }
        val bytes = out.readByteArray()
        bytes[10] = (bytes[10].toInt() xor 1).toByte()
        assertFailsWith<ChannelException> { SegmentReader(Buffer().write(bytes), key, byteArrayOf(1)).buffer().readByteArray() }
        assertFailsWith<ChannelException> { SegmentReader(Buffer().write(bytes.copyOf(bytes.size - 30)), key, byteArrayOf(1)).buffer().readByteArray() }
    }

    @Test
    fun pairingLinksParse() {
        val l = PairingLink.parse("muster://pair?c=AAAAAAAAAAAAAAAAAAAAAA&k=" + "A".repeat(43) + "&lan=https%3A%2F%2F192.168.1.2%3A47823&pin=abc&pub=https%3A%2F%2Ffiles.example.com&v=1")
        assertEquals("https://192.168.1.2:47823", l.lan)
        assertEquals("https://files.example.com", l.public)
        assertFailsWith<IllegalArgumentException> { PairingLink.parse("https://example.com") }
        assertFailsWith<IllegalArgumentException> { PairingLink.parse("muster://pair?v=1&c=AA&k=BB&lan=https%3A%2F%2Fx") }
        assertFailsWith<IllegalArgumentException> { PairingLink.parse("muster://pair?v=1&c=AAAAAAAAAAAAAAAAAAAAAA&k=" + "A".repeat(43) + "&lan=http%3A%2F%2Fplain") }
    }

    @Suppress("unused")
    private fun File.sha() = MessageDigest.getInstance("SHA-256").digest(source().buffer().readByteArray())
}
