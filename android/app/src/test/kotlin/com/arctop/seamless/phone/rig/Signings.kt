package com.arctop.seamless.phone.rig

import com.arctop.seamless.phone.core.Signing
import com.arctop.seamless.phone.core.UnlockMessage

/**
 * Something for the approver key to sign in a test: the unlock of a project named [of], as :core makes it. A test can
 * hand the key nothing else, and no bytes of its own: that is the point of [Signing].
 */
internal fun signing(of: String = "example-ops"): Signing =
    UnlockMessage("01PH0NE0000000000000000001", "01PH0NE0000000000000000002", of, "01PH0NE0000000000000000003", ByteArray(32)).signing()
