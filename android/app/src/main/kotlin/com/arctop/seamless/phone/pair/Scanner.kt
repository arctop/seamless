package com.arctop.seamless.phone.pair

import androidx.compose.runtime.Composable

/**
 * Something that reads the server's code with the camera ([CameraScanner], once the app has a [Decoder]). Until then
 * the line is typed or pasted. A scanner hands over the text it read and nothing else: [PairingText.parse] judges it
 * as it judges a typed line, and the app registers no URL scheme for it.
 */
interface Scanner {
    /** Draws the camera's view until it has read a code ([onText]) or the owner turned away ([onClose]). */
    @Composable
    fun Scan(onText: (String) -> Unit, onClose: () -> Unit)
}
