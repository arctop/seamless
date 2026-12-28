package com.arctop.seamless.phone.pair

import com.arctop.seamless.phone.Vectors
import com.arctop.seamless.phone.Vectors.text
import com.google.zxing.BarcodeFormat
import com.google.zxing.BinaryBitmap
import com.google.zxing.EncodeHintType
import com.google.zxing.MultiFormatReader
import com.google.zxing.MultiFormatWriter
import com.google.zxing.PlanarYUVLuminanceSource
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.decoder.ErrorCorrectionLevel
import java.util.Random
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * The app reads what the server draws: the server's own symbols (internal/qr/testdata), seen as a camera sees a
 * code on a monitor, and handed to the app's decoder as the camera's frames are. And what a stranger may hold
 * before the lens instead never throws, never costs long, and never reads as a text it is not.
 *
 * A phone held up to a screen is never still, and the camera hands over many frames a second. So where a frame is
 * hard, the measure is how many of a handful of frames read, each a little different, and one is enough to pair.
 */
class QrDecoderTest {
    private val decoder = QrDecoder()

    /** A frame as a phone's camera makes one: never quite in focus, never quite clean. */
    private val camera = Shot(1280, 960, blur = 0.7, grain = 3)

    /** The longest pairing text there is: the longest name a host has (253), the longest port, 365 bytes in all. */
    private val longest = "seamless-pair:1?url=https%3A%2F%2F" + "a".repeat(63) + "." + "b".repeat(63) + "." + "c".repeat(63) + "." +
        "d".repeat(56) + ".test%3A65535&leaf=" + "ab".repeat(32)

    private fun read(symbol: Symbol, shot: Shot): String? = decoder.decode(shot.of(symbol), shot.width, shot.height).also {
        assertTrue("a frame of \"${symbol.text.take(30)}\" read as another text", it == null || it == symbol.text)
    }

    /** How many of [count] frames like [shot] read: each a little nearer or farther, turned and moved, as a hand holds a phone. */
    private fun held(symbol: Symbol, shot: Shot, count: Int = 8, seed: Long = 1): Int {
        val random = Random(seed)
        return (0 until count).count {
            read(
                symbol,
                shot.copy(
                    pitch = shot.pitch * (0.95 + 0.1 * random.nextDouble()),
                    angle = shot.angle - 5 + 10 * random.nextDouble(),
                    dx = shot.dx - 20 + 40 * random.nextDouble(),
                    dy = shot.dy - 20 + 40 * random.nextDouble(),
                    seed = random.nextLong(),
                ),
            ) != null
        }
    }

    /** What a few frames of [symbol] read as, of any text: the first that reads. */
    private fun scanned(symbol: Symbol, shot: Shot = Shot(1280, 960, blur = 0.5).filling(0.85, symbol.size)): String? {
        val random = Random(5)
        repeat(6) {
            val frame = shot.copy(pitch = shot.pitch * (0.95 + 0.1 * random.nextDouble()), angle = -4 + 8 * random.nextDouble(), seed = random.nextLong())
            decoder.decode(frame.of(symbol), frame.width, frame.height)?.let { return it }
        }
        return null
    }

    private fun atLeast(least: Int, read: Int, of: Int, what: String) {
        println("scanner: $what: $read of $of frames read")
        assertTrue("$what: $read of $of frames read, and $least were wanted", read >= least)
    }

    // -----------------------------------------------------------------------------------------------------------------
    // What the server draws.

    /**
     * The library's writer stands in for the server's where the server's file has no symbol of a text. It may:
     * it draws the server's four symbols module for module, the choice of mask included.
     */
    @Test
    fun theLibrarysWriterDrawsTheServersSymbols() {
        for (symbol in ServerSymbols.all) {
            val written = drawn(symbol.text)
            assertEquals(symbol.size, written.size)
            for (row in 0 until symbol.size) assertTrue("row $row of ${symbol.size}", symbol.dark[row].contentEquals(written.dark[row]))
        }
    }

    @Test
    fun theServersCodesAreReadAtTheSizesACameraSends() {
        for ((width, height) in listOf(640 to 480, 1280 to 960, 1920 to 1080)) {
            for (symbol in ServerSymbols.all) {
                // A phone held upright sends its frames lying on their side: the code is turned by a quarter in them.
                val shot = camera.copy(width = width, height = height, angle = 90.0).filling(0.75, symbol.size)
                atLeast(3, held(symbol, shot, count = 6), 6, "${symbol.size} modules in ${width}x$height")
            }
        }
    }

    @Test
    fun aPairingCodeIsReadHoweverThePhoneIsTurned() {
        for (symbol in ServerSymbols.pairing) {
            val all = (0 until 360 step 30).count { read(symbol, camera.copy(angle = it + 3.0).filling(0.5, symbol.size)) != null }
            atLeast(8, all, 12, "${symbol.size} modules, turned all the way round")
        }
    }

    /**
     * A code on a monitor at an arm's length is a small part of the picture. It reads from about three and a half
     * of the camera's pixels to a module, wherever it is in the frame; that is why the camera is asked for a large
     * frame (frameSize). Below two it never reads: the phone has to come nearer, and the picture shows the owner so.
     */
    @Test
    fun aSmallCodeAnywhereInTheFrameIsRead() {
        for (symbol in ServerSymbols.pairing + drawn(longest)) {
            val small = camera.copy(width = 1440, height = 1080, pitch = 3.6, angle = 90.0)
            val reach = 3.6 * (symbol.size + 8) / 2 + 30
            val corners = listOf(-1 to -1, 1 to -1, -1 to 1, 1 to 1, 0 to 0)
            val read = corners.sumOf { (x, y) -> held(symbol, small.copy(dx = x * (720 - reach), dy = y * (540 - reach)), count = 3, seed = 7L + x + 3 * y) }
            atLeast(8, read, 15, "${symbol.size} modules at 3.6 pixels a module, in the corners and the middle")
            assertEquals("${symbol.size} modules at 1.8 pixels a module", 0, held(symbol, small.copy(pitch = 1.8), count = 4))
        }
    }

    @Test
    fun aPairingCodeIsReadOutOfFocusUnevenlyLitFromTheSideAndOnABusyPage() {
        for (symbol in ServerSymbols.pairing) {
            val shot = camera.filling(0.5, symbol.size)
            val modules = "${symbol.size} modules"
            atLeast(4, held(symbol, shot.copy(blur = 0.15 * shot.pitch)), 8, "$modules, out of focus by a seventh of a module")
            atLeast(4, held(symbol, shot.copy(shade = 0.7)), 8, "$modules, one side of the frame at a third of the light")
            atLeast(4, held(symbol, shot.copy(tilt = 0.15)), 8, "$modules, seen from the side")
            atLeast(4, held(symbol, shot.copy(busy = true)), 8, "$modules, on a busy page")
            atLeast(4, held(symbol, shot.copy(inverted = true)), 8, "$modules, light on dark")
            atLeast(3, held(symbol, shot.copy(blur = 0.2 * shot.pitch, shade = 0.4, tilt = 0.1, busy = true, grain = 6)), 8, "$modules, all of it at once")
        }
    }

    /** What it does not read, said here so that nobody takes it for read: none of it is a code on a monitor in use. */
    @Test
    fun whatIsNotRead() {
        val symbol = ServerSymbols.pairing.first()
        val shot = camera.filling(0.5, symbol.size)
        assertEquals("out of focus by a whole module", 0, held(symbol, shot.copy(blur = shot.pitch), count = 4))
        assertEquals("a corner outside the frame", 0, held(symbol, shot.copy(dx = 640.0 - shot.pitch * 12), count = 4))
        val covered = symbol.with { dark -> for (y in 0 until 9) for (x in 0 until 9) dark[y][x] = false }
        assertEquals("a corner covered", 0, held(covered, shot, count = 4))
    }

    @Test
    fun theLongestPairingTextIsRead() {
        assertEquals(365, longest.length)
        // The app takes it as a pairing text, so it is one the server can make and a phone can be shown.
        assertEquals(longest, PairingText.parse(longest).text)
        val symbol = drawn(longest)
        assertEquals("version 15, the server's 255 pixels wide on its page", 77, symbol.size)
        for ((width, height) in listOf(640 to 480, 1280 to 960, 1920 to 1080)) {
            atLeast(4, held(symbol, camera.copy(width = width, height = height, angle = 90.0).filling(0.8, symbol.size), count = 6), 6, "the longest pairing text in ${width}x$height")
        }
    }

    @Test
    fun aFrameLargerThanTheLibraryIsGivenIsThinnedAndRead() {
        val symbol = ServerSymbols.pairing.first()
        val shot = Shot(3840, 2160, blur = 1.5, grain = 3).filling(0.4, symbol.size)
        assertTrue(shot.width * shot.height > QrDecoder.MAX_PIXELS)
        atLeast(2, held(symbol, shot, count = 3), 3, "a frame of 3840x2160")
    }

    // -----------------------------------------------------------------------------------------------------------------
    // What a stranger may hold before the lens.

    @Test
    fun aFrameWithoutACodeIsNoCode() {
        val random = Random(3)
        for ((width, height) in listOf(640 to 480, 1280 to 960, 21 to 21, 40 to 30, 1 to 1, 0 to 0, 7 to 2000)) {
            for (shade in listOf(0, 128, 255)) assertNull(decoder.decode(ByteArray(width * height) { shade.toByte() }, width, height))
            repeat(4) { assertNull(decoder.decode(ByteArray(width * height).also(random::nextBytes), width, height)) }
        }
        assertNull("a busy page", decoder.decode(camera.copy(busy = true, pitch = 0.0001).of(ServerSymbols.all.first()), 1280, 960))
        // A frame that is not what it says it is.
        assertNull(decoder.decode(ByteArray(100), 640, 480))
        assertNull(decoder.decode(ByteArray(640 * 480), -640, -480))
        assertNull(decoder.decode(ByteArray(0), Int.MAX_VALUE, Int.MAX_VALUE))
    }

    /** A symbol with modules changed reads as what it was, or not at all. The error correction is the library's. */
    @Test
    fun aDamagedSymbolIsTheSameTextOrNoCode() {
        val random = Random(9)
        for (symbol in ServerSymbols.all) {
            val shot = Shot(640, 480, blur = 0.5).filling(0.9, symbol.size)
            var read = 0
            var frames = 0
            for (share in listOf(0.01, 0.03, 0.06, 0.12, 0.25, 0.5)) {
                repeat(4) {
                    val damaged = symbol.with { dark ->
                        repeat((share * symbol.size * symbol.size).toInt()) {
                            val x = random.nextInt(symbol.size)
                            val y = random.nextInt(symbol.size)
                            dark[y][x] = !dark[y][x]
                        }
                    }
                    frames++
                    if (read(damaged, shot) != null) read++
                }
            }
            // A blot in the middle of it, and the half of it gone.
            for (part in listOf(0.2, 0.5)) {
                val blotted = symbol.with { dark ->
                    val from = ((1 - part) / 2 * symbol.size).toInt()
                    for (y in from until symbol.size - from) for (x in from until symbol.size - from) dark[y][x] = true
                }
                frames++
                if (read(blotted, shot) != null) read++
            }
            frames++
            if (read(symbol.with { dark -> for (y in symbol.size / 2 until symbol.size) dark[y].fill(false) }, shot) != null) read++
            println("scanner: ${symbol.size} modules, damaged: $read of $frames frames still read, as the text they were")
            assertTrue("a little damage is corrected", read > 0)
            assertTrue("half of a symbol is not", read < frames)
        }
    }

    /**
     * Symbols that hold bytes no encoder chose, with the library's own error correction around them: the library
     * gets past the error correction and has to make sense of random modes, lengths and encodings. Whatever it
     * reads out of them is some text or none, never an exception, and never a pairing text.
     */
    @Test
    fun aSymbolOfBytesNobodyChoseIsSomeTextOrNoCode() {
        val random = Random(18004)
        var texts = 0
        var frames = 0
        for (version in listOf(1, 2, 4, 7, 10)) {
            val side = 17 + 4 * version + 8
            val shot = Shot(side * 4 + 24, side * 4 + 24, pitch = 4.0)
            repeat(if (version < 7) 120 else 40) {
                val data = ByteArray(dataCodewords(version)).also(random::nextBytes)
                // Every way a symbol can start, in turn: the first four bits name what follows.
                data[0] = ((it % 16 shl 4) or (data[0].toInt() and 15)).toByte()
                val symbol = symbolOf(data, version, mask = random.nextInt(8))
                val text = decoder.decode(shot.of(symbol), shot.width, shot.height)
                frames++
                if (text != null) {
                    texts++
                    assertTrue("random bytes read as a pairing text", refused(text))
                }
            }
        }
        println("scanner: symbols of random bytes: $texts of $frames read as some text, none of them a pairing text")
        assertTrue("the library made sense of none of them: the symbols are not what this test means them to be", texts > frames / 20)
    }

    /** The other ways the standard has of writing a symbol, by the library's own encoder: each is some text or none. */
    @Test
    fun aSymbolInAnotherModeOrEncodingIsJudgedAsTheTextItSays() {
        val line = ServerSymbols.pairing.first().text
        val odd = listOf(
            "0123456789".repeat(40) to null,
            "HTTPS://SEAMLESS.EXAMPLE.TEST:8443/ $%*+-./:".repeat(4) to null,
            String(CharArray(256) { it.toChar() }) to mapOf(EncodeHintType.CHARACTER_SET to "ISO-8859-1"),
            "\u70b9\u8302\u6728\u9670" to mapOf(EncodeHintType.CHARACTER_SET to "Shift_JIS"),
            "seamless-pair:1?url=\u00e9&leaf=" to mapOf(EncodeHintType.CHARACTER_SET to "UTF-8"),
            "\u0434\u043e\u043c seamless-pair:1" to mapOf(EncodeHintType.CHARACTER_SET to "ISO-8859-5"),
            "010123456789012815051231" to mapOf(EncodeHintType.GS1_FORMAT to true),
            "seamless" to mapOf(EncodeHintType.QR_VERSION to 40),
            "" to null,
            " $line\n" to null,
            line.replace("seamless-pair:1", "seamless-pair:2") to null,
            line.replace("https", "http") to null,
            "$line&more=1" to null,
        )
        var read = 0
        for ((text, hints) in odd) {
            // Read or not, nothing was thrown. A space around the line is dropped as around a typed one, and
            // nothing else is forgiven.
            val scanned = scanned(drawn(text, hints = hints)) ?: continue
            read++
            assertEquals(text.take(40), text.trim() != line, refused(scanned))
        }
        println("scanner: symbols in other modes and encodings: $read of ${odd.size} read as some text")
        assertTrue("$read of ${odd.size} were read at all", read >= odd.size - 2)
        // The largest symbol the standard has, full: 2,953 bytes at the lowest level.
        val full = drawn("x".repeat(2953), ErrorCorrectionLevel.L)
        assertEquals(177, full.size)
        val whole = scanned(full, Shot(1920, 1080, blur = 0.5).filling(0.97, full.size))
        assertTrue(whole == null || whole == full.text && refused(whole))
        // The same pairing text, written with a header that names an encoding: the same text, so the same judgment.
        val named = drawn(line, hints = mapOf(EncodeHintType.CHARACTER_SET to "UTF-8"))
        assertTrue("another symbol than the server's", !named.dark.contentDeepEquals(ServerSymbols.pairing.first().dark))
        assertEquals(line, scanned(named))
    }

    /** QR codes and nothing else: a pairing text drawn as a code of another kind is no code, though a reader of all kinds reads it. */
    @Test
    fun aCodeOfAnotherKindIsNoCode() {
        val line = "seamless-pair:1?url=https%3A%2F%2Fseamless.example.test%3A8443&leaf=" + "ab".repeat(32)
        val kinds = listOf(
            Triple(BarcodeFormat.AZTEC, line, 600 to 600),
            Triple(BarcodeFormat.DATA_MATRIX, line, 600 to 600),
            Triple(BarcodeFormat.PDF_417, line, 1000 to 400),
            Triple(BarcodeFormat.CODE_128, "seamless-pair:1", 900 to 240),
        )
        for ((kind, text, size) in kinds) {
            val bits = MultiFormatWriter().encode(text, kind, size.first, size.second)
            val (width, height) = 1280 to 960
            val frame = ByteArray(width * height) { 235.toByte() }
            val (left, top) = (width - bits.width) / 2 to (height - bits.height) / 2
            for (y in 0 until bits.height) for (x in 0 until bits.width) if (bits[x, y]) frame[(top + y) * width + left + x] = 20
            val any = MultiFormatReader().decode(BinaryBitmap(HybridBinarizer(PlanarYUVLuminanceSource(frame, width, height, 0, 0, width, height, false))))
            assertEquals("$kind: the frame shows a code of that kind", text, any.text)
            assertNull("$kind", decoder.decode(frame, width, height))
        }
    }

    /** What [PairingText.parse] says of a text the scanner read: it is the only judge, and it only ever refuses. */
    private fun refused(text: String): Boolean = try {
        PairingText.parse(text)
        false
    } catch (_: PairingText.Refused) {
        true
    }

    /** The texts the server's vectors refuse are refused when a symbol says them, too: the scanner forgives nothing. */
    @Test
    fun aRefusedLineIsRefusedWhenItIsScanned() {
        var read = 0
        for (line in Vectors.noPairingTexts) {
            val text = line.text("text")
            // What does not fit a symbol is no symbol.
            val symbol = try {
                drawn(text)
            } catch (_: Exception) {
                continue
            }
            val scanned = scanned(symbol) ?: continue
            read++
            assertTrue(line.text("name"), refused(scanned))
        }
        println("scanner: the vectors' refused lines: $read of ${Vectors.noPairingTexts.size} were read from a symbol, and refused")
        assertTrue("$read of the refused lines were read", read > 20)
        // And the lines it takes are scanned as they were written, the space around one included.
        for (line in Vectors.pairingTexts) {
            val text = line.text("text")
            assertEquals(line.text("name"), text, scanned(drawn(text)))
        }
    }

    // -----------------------------------------------------------------------------------------------------------------
    // What a frame costs.

    /** A frame full of the corner marks of QR codes, of sizes that differ so that the library takes none for a symbol's. */
    private fun corners(width: Int, height: Int): ByteArray {
        val frame = ByteArray(width * height) { 235.toByte() }
        val random = Random(3)
        var y = 2
        while (y + 24 < height) {
            var x = 2
            while (x + 24 < width) {
                val module = 2 + random.nextInt(2)
                for (j in 0 until 7 * module) {
                    for (i in 0 until 7 * module) {
                        val a = i / module
                        val b = j / module
                        if (a == 0 || a == 6 || b == 0 || b == 6 || (a in 2..4 && b in 2..4)) frame[(y + j) * width + x + i] = 20
                    }
                }
                x += 8 * module + random.nextInt(2)
            }
            y += 23
        }
        return frame
    }

    private fun millis(frame: ByteArray, width: Int, height: Int, times: Int): Double {
        val took = LongArray(times) {
            val from = System.nanoTime()
            decoder.decode(frame, width, height)
            System.nanoTime() - from
        }.sorted()
        return took[times / 2] / 1e6
    }

    /**
     * The library looks at every three of the corner marks it found, so a picture of nothing but corner marks costs
     * it their number cubed: seconds for a frame of 1280 by 960, minutes for a larger one. The decoder gives such a
     * frame up early. Timed here against an ordinary frame, so that a slow computer is slow for both.
     */
    @Test
    fun aPictureMadeToCostTimeCostsNoMoreThanAnOrdinaryFrame() {
        val symbol = ServerSymbols.pairing.first()
        for ((width, height) in listOf(640 to 480, 1280 to 960, 1920 to 1080)) {
            val code = camera.copy(width = width, height = height, busy = true).filling(0.5, symbol.size).of(symbol)
            val busy = camera.copy(width = width, height = height, busy = true, pitch = 0.0001).of(symbol)
            val hostile = corners(width, height)
            repeat(20) { decoder.decode(busy, width, height) }
            val ordinary = maxOf(millis(code, width, height, 15), millis(busy, width, height, 15))
            assertNull(decoder.decode(hostile, width, height))
            val made = millis(hostile, width, height, 5)
            println("scanner: a frame of ${width}x$height costs %.1f ms with a code or a busy page, %.1f ms when made of corner marks".format(ordinary, made))
            assertTrue("a frame of corner marks cost $made ms, an ordinary one $ordinary ms", made < 5 * ordinary + 50)
        }
    }
}
