package com.arctop.seamless.phone.pair

import com.google.zxing.EncodeHintType
import com.google.zxing.common.BitArray
import com.google.zxing.qrcode.decoder.ErrorCorrectionLevel
import com.google.zxing.qrcode.decoder.Version
import com.google.zxing.qrcode.encoder.ByteMatrix
import com.google.zxing.qrcode.encoder.Encoder
import java.io.File
import java.util.Random
import kotlin.math.ceil
import kotlin.math.floor

/** A QR symbol without its light border: [dark] row by row, and the [text] it says. */
internal class Symbol(val text: String, val dark: Array<BooleanArray>) {
    val size: Int get() = dark.size

    /** The same symbol with other modules: [change] gets a copy to write into. */
    fun with(change: (Array<BooleanArray>) -> Unit): Symbol = Symbol(text, Array(size) { dark[it].copyOf() }.also(change))
}

/**
 * The symbols the server draws, read where its tests keep them (internal/qr/testdata/coreimage.txt): never a copy.
 * The server's encoder is held to that file module for module, so these are its codes: versions 1, 8 (a pairing
 * text), 10 (one with a long name) and 20, the largest it draws.
 */
internal object ServerSymbols {
    /** The tests run in android/app. */
    private val file = File("../../internal/qr/testdata/coreimage.txt").also {
        check(it.isFile) { "${it.absolutePath} is no file: the scanner's tests read the server's symbols there" }
    }

    val all: List<Symbol> = ("\n" + file.readText().trim()).split("\n# ").drop(1).map { part ->
        val rows = part.split("\n")
        Symbol(rows[0], Array(rows.size - 1) { y -> BooleanArray(rows[y + 1].length) { x -> rows[y + 1][x] == '#' } })
    }.also { symbols ->
        check(symbols.map { it.size } == listOf(21, 49, 57, 97)) { "the server's symbols are not the four this was written for" }
        check(symbols.all { symbol -> symbol.dark.all { it.size == symbol.size } })
    }

    /** The pairing texts among them. */
    val pairing: List<Symbol> = all.filter { it.text.startsWith("seamless-pair:") }

    /** The largest symbol the server draws: 97 modules on a side, 666 bytes. */
    val largest: Symbol = all.last()
}

/**
 * [text] as the library's own encoder draws it at the server's level, M, for the texts the server's file has no
 * symbol of. [QrDecoderTest] holds this encoder to the server's four symbols, module for module.
 */
internal fun drawn(text: String, level: ErrorCorrectionLevel = ErrorCorrectionLevel.M, hints: Map<EncodeHintType, Any>? = null): Symbol {
    val matrix = Encoder.encode(text, level, hints).matrix
    return Symbol(text, Array(matrix.height) { y -> BooleanArray(matrix.width) { x -> matrix.get(x, y).toInt() == 1 } })
}

/** How many data codewords a symbol of [version] holds at level M. */
internal fun dataCodewords(version: Int): Int = Version.getVersionForNumber(version).let {
    it.totalCodewords - it.getECBlocksForLevel(ErrorCorrectionLevel.M).totalECCodewords
}

/**
 * A symbol of [version] whose data codewords are [data], whatever they say: the library's own error correction and
 * its own drawing, around bytes that no encoder chose. A reader gets past the error correction of such a symbol and
 * has to make sense of what it holds. (The two steps are the library's, and not public: they are called by name.)
 */
internal fun symbolOf(data: ByteArray, version: Int, mask: Int): Symbol {
    val level = ErrorCorrectionLevel.M
    val of = Version.getVersionForNumber(version)
    val blocks = of.getECBlocksForLevel(level)
    require(data.size == of.totalCodewords - blocks.totalECCodewords)
    val bits = BitArray().also { for (byte in data) it.appendBits(byte.toInt() and 255, 8) }
    val number = Int::class.javaPrimitiveType
    val codewords = Encoder::class.java.getDeclaredMethod("interleaveWithECBytes", BitArray::class.java, number, number, number)
        .apply { isAccessible = true }.invoke(null, bits, of.totalCodewords, data.size, blocks.numBlocks) as BitArray
    val matrix = ByteMatrix(of.dimensionForVersion, of.dimensionForVersion)
    Class.forName("com.google.zxing.qrcode.encoder.MatrixUtil")
        .getDeclaredMethod("buildMatrix", BitArray::class.java, ErrorCorrectionLevel::class.java, Version::class.java, number, ByteMatrix::class.java)
        .apply { isAccessible = true }.invoke(null, codewords, level, of, mask, matrix)
    return Symbol("", Array(matrix.height) { y -> BooleanArray(matrix.width) { x -> matrix.get(x, y).toInt() == 1 } })
}

/**
 * How a camera sees a symbol: a frame of [width] by [height] with the symbol at [pitch] pixels a module, turned by
 * [angle] degrees, its middle [dx], [dy] pixels off the frame's, seen from the side by [tilt] (0 is straight on; the
 * far edge is that much smaller than the near one), [blur] pixels out of focus, lit [shade] darker at the left edge
 * than at the right, on a surround that is plain or [busy] with other things, and [inverted] where light and dark
 * are exchanged. The light border is [quiet] modules, as the server draws it.
 */
internal data class Shot(
    val width: Int = 640,
    val height: Int = 480,
    val pitch: Double = 6.0,
    val angle: Double = 0.0,
    val dx: Double = 0.0,
    val dy: Double = 0.0,
    val tilt: Double = 0.0,
    val blur: Double = 0.0,
    val shade: Double = 0.0,
    val busy: Boolean = false,
    val inverted: Boolean = false,
    val quiet: Int = 4,
    val ink: Int = 24,
    val paper: Int = 232,
    val ground: Int = 96,
    val grain: Int = 0,
    val seed: Long = 1,
) {
    /** The pitch at which a symbol of [modules] with its border is [part] of the frame's shorter side. */
    fun filling(part: Double, modules: Int): Shot = copy(pitch = part * minOf(width, height) / (modules + 2 * quiet))
}

/** The frame's brightness, row by row, as the camera hands it to a [Decoder]. */
internal fun Shot.of(symbol: Symbol): ByteArray {
    val n = symbol.size
    val random = Random(seed)
    // What lies around the page's code: other things in blocks of a few pixels, some of them as dark as ink.
    val blocks = if (busy) Array(height / 4 + 1) { IntArray(width / 4 + 1) { if (random.nextInt(3) == 0) ink else ground + random.nextInt(120) } } else null
    // StrictMath: the same frame on every computer.
    val turn = StrictMath.toRadians(angle)
    val c = StrictMath.cos(turn)
    val s = StrictMath.sin(turn)
    val light = FloatArray(width * height)
    val samples = 3
    // Far from the symbol there is nothing to draw finely.
    val near = pitch * (n / 2.0 + quiet) * 1.8 + 2
    for (y in 0 until height) {
        for (x in 0 until width) {
            val mx = x + 0.5 - width / 2.0 - dx
            val my = y + 0.5 - height / 2.0 - dy
            if (mx * mx + my * my > near * near) {
                light[y * width + x] = (blocks?.get(y / 4)?.get(x / 4) ?: ground).toFloat()
                continue
            }
            var sum = 0
            for (j in 0 until samples) {
                for (i in 0 until samples) {
                    // The frame's point, from the middle of the symbol; then as the page lies, straight and unturned.
                    val fx = x + (i + 0.5) / samples - width / 2.0 - dx
                    val fy = y + (j + 0.5) / samples - height / 2.0 - dy
                    val depth = 1 + tilt * (fx / width + fy / height)
                    val px = fx / depth
                    val py = fy / depth
                    val u = floor((c * px + s * py) / pitch + n / 2.0).toInt()
                    val v = floor((-s * px + c * py) / pitch + n / 2.0).toInt()
                    sum += when {
                        u in 0 until n && v in 0 until n -> if (symbol.dark[v][u]) ink else paper
                        u in -quiet until n + quiet && v in -quiet until n + quiet -> paper
                        blocks != null -> blocks[y / 4][x / 4]
                        else -> ground
                    }
                }
            }
            light[y * width + x] = sum.toFloat() / (samples * samples)
        }
    }
    val soft = if (blur > 0) blurred(light, width, height, blur) else light
    return ByteArray(width * height) { at ->
        var value = soft[at].toDouble()
        if (inverted) value = 255 - value
        if (shade > 0) value *= 1 - shade * (1 - (at % width).toDouble() / width)
        if (grain > 0) value += random.nextGaussian() * grain
        value.toInt().coerceIn(0, 255).toByte()
    }
}

private fun blurred(light: FloatArray, width: Int, height: Int, sigma: Double): FloatArray {
    val reach = ceil(sigma * 3).toInt()
    val weights = FloatArray(2 * reach + 1) { StrictMath.exp(-0.5 * (it - reach) * (it - reach) / (sigma * sigma)).toFloat() }
    val total = weights.sum()
    val across = FloatArray(light.size)
    for (y in 0 until height) {
        for (x in 0 until width) {
            var sum = 0f
            for (k in -reach..reach) sum += weights[k + reach] * light[y * width + (x + k).coerceIn(0, width - 1)]
            across[y * width + x] = sum / total
        }
    }
    val down = FloatArray(light.size)
    for (y in 0 until height) {
        for (x in 0 until width) {
            var sum = 0f
            for (k in -reach..reach) sum += weights[k + reach] * across[(y + k).coerceIn(0, height - 1) * width + x]
            down[y * width + x] = sum / total
        }
    }
    return down
}
