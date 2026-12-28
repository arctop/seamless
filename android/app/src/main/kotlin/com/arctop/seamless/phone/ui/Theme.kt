package com.arctop.seamless.phone.ui

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.ExperimentalTextApi
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.Font
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontVariation
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp
import com.arctop.seamless.phone.R

// The console's design language on a phone: its tokens by their own names (the [data-theme] blocks at the top of
// internal/console/static/console.css), its three voices of type, and its one rule of color. Amber is what waits on
// the owner and nothing else; a kind has a word and an icon, never a color of its own. A color that changes there
// changes here by hand, and the page's own in res/values/colors.xml, which paints the window before the first frame.

/** One theme's colors. */
class Palette(
    val dark: Boolean,
    val paper: Color,
    val surface: Color,
    val surface2: Color,
    val surface3: Color,
    val border: Color,
    val borderStrong: Color,
    val ink: Color,
    val ink2: Color,
    val muted: Color,
    val faint: Color,
    val brand: Color,
    val brandSoft: Color,
    val brandInk: Color,
    val count: Color,
    val countSoft: Color,
    val ok: Color,
    val okSoft: Color,
    val wait: Color,
    val waitSoft: Color,
    val danger: Color,
    val dangerSoft: Color,
    /** The two panels of the seam mark, a shade deeper at night. */
    val near: Color,
    val far: Color,
) {
    /** What a block of the page is made of: at night a step above the page's black, by day the paper's white. */
    val card: Color get() = if (dark) surface2 else surface
}

val Daylight = Palette(
    dark = false,
    paper = Color(0xfff4f2ec),
    surface = Color(0xfffffdf8),
    surface2 = Color(0xfff1eee6),
    surface3 = Color(0xffe8e4d9),
    border = Color(0x1f28265a),
    borderStrong = Color(0x3828265a),
    ink = Color(0xff15162a),
    ink2 = Color(0xff383a52),
    muted = Color(0xff4a4d66),
    faint = Color(0xff5f6278),
    brand = Color(0xff4448d8),
    brandSoft = Color(0xffe9e8fb),
    brandInk = Color(0xffffffff),
    count = Color(0xffa73c18),
    countSoft = Color(0xfffbe6dc),
    ok = Color(0xff0a6843),
    okSoft = Color(0xffe0efe5),
    wait = Color(0xff835408),
    waitSoft = Color(0xfff5ead3),
    danger = Color(0xffac2740),
    dangerSoft = Color(0xfff8e3e4),
    near = Color(0xff3f56e8),
    far = Color(0xff2c3ec6),
)

val Night = Palette(
    dark = true,
    paper = Color(0xff07080e),
    surface = Color(0xff0d1018),
    surface2 = Color(0xff131725),
    surface3 = Color(0xff1a1f30),
    border = Color(0x1a96a0ff),
    borderStrong = Color(0x3096a0ff),
    ink = Color(0xffeceefb),
    ink2 = Color(0xffc1c6de),
    muted = Color(0xffa9afcb),
    faint = Color(0xff9097b3),
    brand = Color(0xff8e96ff),
    brandSoft = Color(0x248e96ff),
    brandInk = Color(0xff0b0c14),
    count = Color(0xffffa98c),
    countSoft = Color(0x24ff8a66),
    ok = Color(0xff4fdc9e),
    okSoft = Color(0x214fdc9e),
    wait = Color(0xfff7c065),
    waitSoft = Color(0x21f7c065),
    danger = Color(0xffff7486),
    dangerSoft = Color(0x24ff7486),
    near = Color(0xff3447cc),
    far = Color(0xff2534a4),
)

/** The three voices: titles and numbers, everything else, and what is copied letter by letter. */
class Faces(val serif: FontFamily, val sans: FontFamily, val mono: FontFamily)

/** Fraunces as the console sets its titles: a little softened, and drawn for the size it stands at. */
@OptIn(ExperimentalTextApi::class)
private fun fraunces(weight: FontWeight) = Font(
    R.font.fraunces, weight,
    variationSettings = FontVariation.Settings(
        FontVariation.weight(weight.weight), FontVariation.Setting("opsz", 40f), FontVariation.Setting("SOFT", 60f),
    ),
)

@OptIn(ExperimentalTextApi::class)
private fun instrument(weight: FontWeight) = Font(
    R.font.instrument_sans, weight, variationSettings = FontVariation.Settings(FontVariation.weight(weight.weight)),
)

/**
 * The console's faces (internal/console/static/fonts, unpacked from woff2, which Android's resources do not take).
 * They hold the Latin letters: any other sign comes from the phone's own faces, as it does in the console. What is
 * copied letter by letter is set in the phone's own mono.
 */
val SeamlessFaces = Faces(
    FontFamily(fraunces(FontWeight.Normal), fraunces(FontWeight.Medium), fraunces(FontWeight.SemiBold)),
    FontFamily(instrument(FontWeight.Normal), instrument(FontWeight.Medium), instrument(FontWeight.SemiBold), instrument(FontWeight.Bold)),
    FontFamily.Monospace,
)

val LocalPalette = staticCompositionLocalOf { Daylight }
val LocalFaces = staticCompositionLocalOf { SeamlessFaces }

/**
 * The sizes, all in sp so that they grow with the system's setting: nothing is under 12, and a sentence the owner must
 * read is 16.
 */
object Type {
    val title: TextStyle
        @Composable get() = TextStyle(
            color = LocalPalette.current.ink, fontFamily = LocalFaces.current.serif, fontWeight = FontWeight.Medium,
            fontSize = 30.sp, lineHeight = 36.sp, letterSpacing = (-0.018).em,
        )

    /** One number that a screen is about. */
    val number: TextStyle
        @Composable get() = TextStyle(
            color = LocalPalette.current.ink, fontFamily = LocalFaces.current.serif, fontWeight = FontWeight.Medium,
            fontSize = 56.sp, lineHeight = 60.sp, letterSpacing = (-0.02).em, fontFeatureSettings = "lnum",
        )
    val section: TextStyle
        @Composable get() = TextStyle(
            color = LocalPalette.current.ink, fontFamily = LocalFaces.current.serif, fontWeight = FontWeight.Medium,
            fontSize = 22.sp, lineHeight = 28.sp, letterSpacing = (-0.01).em,
        )
    val strong: TextStyle
        @Composable get() = TextStyle(
            color = LocalPalette.current.ink, fontFamily = LocalFaces.current.sans, fontWeight = FontWeight.SemiBold,
            fontSize = 16.sp, lineHeight = 22.sp,
        )
    val body: TextStyle
        @Composable get() = TextStyle(
            color = LocalPalette.current.ink2, fontFamily = LocalFaces.current.sans, fontSize = 16.sp, lineHeight = 24.sp,
        )
    val small: TextStyle
        @Composable get() = TextStyle(
            color = LocalPalette.current.muted, fontFamily = LocalFaces.current.sans, fontSize = 14.sp, lineHeight = 20.sp,
        )

    /** The one text in capitals. */
    val label: TextStyle
        @Composable get() = TextStyle(
            color = LocalPalette.current.muted, fontFamily = LocalFaces.current.sans, fontWeight = FontWeight.SemiBold,
            fontSize = 12.sp, lineHeight = 16.sp, letterSpacing = 0.08.em,
        )
    val mono: TextStyle
        @Composable get() = TextStyle(
            color = LocalPalette.current.ink2, fontFamily = LocalFaces.current.mono, fontSize = 14.sp, lineHeight = 20.sp,
        )
}

object Space {
    val xs = 4.dp
    val s = 8.dp
    val m = 12.dp
    val l = 16.dp
    val xl = 24.dp

    /** The least a finger is asked to hit. */
    val target = 48.dp
    /** The corner of a button, and of a block of the page. */
    val radius = 14.dp
    val block = 20.dp
}

@Composable
fun PhoneTheme(dark: Boolean = isSystemInDarkTheme(), content: @Composable () -> Unit) {
    CompositionLocalProvider(LocalPalette provides if (dark) Night else Daylight, content = content)
}
