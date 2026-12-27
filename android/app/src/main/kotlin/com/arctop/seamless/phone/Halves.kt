package com.arctop.seamless.phone

import com.arctop.seamless.phone.link.Approver
import com.arctop.seamless.phone.link.Link
import com.arctop.seamless.phone.link.Upkeep

// A STAND-IN, for the pairing half's own tree alone. The real `Halves` is the screens' and lives in MainActivity.kt:
// delete this file when the two trees are merged. It has the four members that were agreed, and nothing else.
object Halves {
    @Volatile
    var link: Link? = null

    @Volatile
    var approver: Approver? = null

    @Volatile
    var upkeep: Upkeep? = null

    /** Starts the pairing screens. */
    @Volatile
    var pair: (() -> Unit)? = null
}
