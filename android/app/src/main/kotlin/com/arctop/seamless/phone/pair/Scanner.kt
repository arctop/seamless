package com.arctop.seamless.phone.pair

import androidx.compose.runtime.Composable

/**
 * Something that reads the server's code with the camera: [CameraScanner], on a phone that has one. A scanner hands
 * over the text it read and nothing else. It does not judge it: [PairingText.parse] does, as it judges a typed line,
 * and the app registers no URL scheme for it.
 */
interface Scanner {
    /**
     * Draws the camera's view, or says in words why there is none, for as long as it is on the screen. Every text
     * it reads goes to [onText], on the main thread; a code that stays before the lens is one text, said once.
     */
    @Composable
    fun Scan(onText: (String) -> Unit)
}
