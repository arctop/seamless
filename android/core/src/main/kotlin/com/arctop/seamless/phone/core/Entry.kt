package com.arctop.seamless.phone.core

/** One entry of the review of proposals, from the bytes its sum is the hash of. */
class Entry private constructor(
    /** The hash of the bytes as they were handed over: the entry's sum, which a decision binds beside [id]. */
    val sum: Hash,
    val id: String,
    val kind: String,
    val created: String,
    /** What would be done. Its members follow [kind], and this app may not know them all: show every one. */
    val payload: Json.Obj,
) {
    companion object {
        private val VERSION = Json.Num("1")
        private val MEMBERS = setOf("created", "id", "kind", "payload", "v")

        /** Reads one sealed entry, whole or not at all (throws [Refused]). */
        fun read(bytes: ByteArray): Entry {
            val form = Form(sealedObject(bytes), "an entry", VERSION, MEMBERS)
            return Entry(
                sum = Hash.of(bytes),
                id = form.text("id"),
                kind = form.text("kind"),
                created = form.text("created"),
                payload = form.value("payload") as? Json.Obj
                    ?: throw Refused(Fault.TYPE, "an entry: payload is no object"),
            )
        }
    }
}
