package com.arctop.seamless.phone.pair

import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.LuminanceSource
import com.google.zxing.PlanarYUVLuminanceSource
import com.google.zxing.ReaderException
import com.google.zxing.ResultPointCallback
import com.google.zxing.common.GlobalHistogramBinarizer
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.QRCodeReader
import java.util.EnumMap

/**
 * The app's [Decoder]: the ZXing library's reader of QR codes, and of no other format. No other format's reader is
 * named here, so none runs, whatever is held before the lens.
 *
 * What stands before the lens is a stranger's to choose, so a frame costs a bounded amount of work, in three ways.
 * A frame larger than [MAX_PIXELS] is thinned to fit before the library sees it. The library looks for the three
 * corners of a symbol among all the corner marks it finds, and that search grows with their number cubed: past
 * [MAX_CORNERS] of them the frame is given up, as no page with a code to read has that many. And whatever the
 * library throws on a symbol that is broken, or made to break it, is "no code in this frame".
 *
 * Bytes for which the symbol names no encoding are read one character each (ISO-8859-1), as the server writes them:
 * the library would otherwise guess at an encoding from the bytes. The text is handed on as it was read.
 * [PairingText.parse] is its only judge.
 */
class QrDecoder : Decoder {
    override fun decode(luma: ByteArray, width: Int, height: Int): String? {
        if (width < LEAST || height < LEAST || width.toLong() * height > luma.size) return null
        return try {
            val source = source(luma, width, height)
            // Dark from light two ways: against what is around each spot, which reads through uneven light and a
            // small code, and against the whole frame, which reads a code that fills the frame better. Then with
            // dark and light exchanged, which a page that somebody's browser recolored may show.
            val near = BinaryBitmap(HybridBinarizer(source))
            val whole = BinaryBitmap(GlobalHistogramBinarizer(source))
            read(near) ?: read(whole) ?: read(near, exchanged = true) ?: read(whole, exchanged = true)
        } catch (_: Throwable) {
            // Not one of the library's own refusals: too many corners, or a fault of the library on input nobody
            // foresaw. A frame is never worth a crash.
            null
        }
    }

    /** The library's three refusals: no symbol found, one whose error correction does not hold, one that says nonsense. */
    private fun read(picture: BinaryBitmap, exchanged: Boolean = false): String? = try {
        if (exchanged) picture.blackMatrix.flip()
        var corners = 0
        val hints = EnumMap(HINTS)
        hints[DecodeHintType.NEED_RESULT_POINT_CALLBACK] = ResultPointCallback { if (++corners > MAX_CORNERS) throw TooManyCorners() }
        QRCodeReader().decode(picture, hints).text
    } catch (_: ReaderException) {
        null
    }

    private fun source(luma: ByteArray, width: Int, height: Int): LuminanceSource {
        var step = 1
        while ((width / step).toLong() * (height / step) > MAX_PIXELS) step++
        if (step == 1) return PlanarYUVLuminanceSource(luma, width, height, 0, 0, width, height, false)
        // Every step-th pixel of every step-th row. A frame this large has pixels to spare for each module.
        val thinWidth = width / step
        val thinHeight = height / step
        val thin = ByteArray(thinWidth * thinHeight)
        for (y in 0 until thinHeight) {
            var from = y * step * width
            val to = y * thinWidth
            for (x in 0 until thinWidth) {
                thin[to + x] = luma[from]
                from += step
            }
        }
        return PlanarYUVLuminanceSource(thin, thinWidth, thinHeight, 0, 0, thinWidth, thinHeight, false)
    }

    /** It carries no trace of where it was thrown: it is thrown to stop the library, and caught a few lines up. */
    private class TooManyCorners : RuntimeException() {
        override fun fillInStackTrace(): Throwable = this
    }

    companion object {
        /** The most pixels the library is given: a frame of 1920 by 1080. */
        const val MAX_PIXELS = 1920 * 1080

        /**
         * The most corner marks the library may find in one look at a frame, of the four it takes at each. A code
         * on a busy page shows about ten, and a frame of nothing but noise a few dozen.
         */
        const val MAX_CORNERS = 128

        /** The smallest symbol there is has 21 modules on a side. */
        private const val LEAST = 21

        private val HINTS = EnumMap<DecodeHintType, Any>(DecodeHintType::class.java).apply {
            // Every third row is looked at for the corners of a symbol, also in a large frame.
            put(DecodeHintType.TRY_HARDER, true)
            put(DecodeHintType.CHARACTER_SET, "ISO-8859-1")
        }
    }
}
