package com.arctop.seamless.phone.session

import com.arctop.seamless.phone.core.Json
import com.arctop.seamless.phone.core.Leaf
import com.arctop.seamless.phone.link.Ended
import com.arctop.seamless.phone.net.Origin
import com.arctop.seamless.phone.net.Trust
import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.nio.channels.FileChannel
import java.nio.file.Files
import java.nio.file.StandardCopyOption
import java.nio.file.StandardOpenOption

// What this phone keeps on its disk of a pairing: ids, names, the server's address, how its certificate is judged,
// and the certificate's fingerprint. No key (they stay in the keystore, found by an id), no token, nothing the
// server ever showed. A copy of this file on another phone names a pairing and opens nothing.

/** A server and how its certificate is judged. */
data class Reach(val url: String, val pinned: Boolean, val leaf: Leaf) {
    val origin: Origin get() = Origin.parse(url)

    /** How a connection to it is judged. In system mode the remembered leaf judges nothing: a renewal passes. */
    val trust: Trust get() = if (pinned) Trust.Pinned(leaf) else Trust.System
}

/** The pairing this phone has, or asks for. */
data class Pairing(
    val reach: Reach,
    /** The device id the server gave, and the name this phone asked to be known by. */
    val device: String,
    val name: String,
    /** Which keys in the keystore are this pairing's. */
    val keys: String,
    /** While it waits: the code that names the waiting row at the server. It is no secret. Empty once paired. */
    val code: String,
    /** Once paired: the approver credential's id at the server. Empty while it waits. */
    val credential: String,
) {
    val waiting: Boolean get() = credential.isEmpty()
}

/**
 * A pairing that ended here before the server could be told. What is kept is what it takes to tell it, and what ends
 * the telling: a server that never answers is not asked for ever, with a fresh signature each time.
 *
 * @param since when the pairing ended here, in seconds of the phone's clock; 0 in a record written before there was
 * one, which the next start stamps.
 * @param tries how often the transport key signed for this server since, without the server taking the news.
 */
data class Leaving(val reach: Reach, val device: String, val keys: String, val since: Long = 0, val tries: Int = 0)

/** All of it. */
data class Record(
    val pairing: Pairing? = null,
    val leaving: List<Leaving> = emptyList(),
    /** Why the last pairing ended, until another begins. */
    val ended: Ended? = null,
    /** The server's certificate was renewed, and nobody was told yet (system mode). */
    val renewed: Boolean = false,
)

/** What the disk said. */
sealed interface Read {
    class Whole(val record: Record) : Read

    /**
     * There is a file, and it is not one this app wrote whole. Nothing is concluded from it and nothing is deleted:
     * the phone may still be paired at the server, and its keys may still be in the keystore.
     */
    data object Unreadable : Read
}

/**
 * The record's file. It is replaced whole or not at all: written beside itself, forced to the disk, then renamed
 * over the old one, which is one step for the file system. A crash leaves the old file or the new one.
 */
class RecordFile(private val directory: File) {
    private val file = File(directory, NAME)
    private val next = File(directory, "$NAME.new")

    fun read(): Read {
        // What a crash left of a write that never became the file.
        next.delete()
        if (!file.exists()) return Read.Whole(Record())
        return try {
            Read.Whole(decode(file.readBytes()))
        } catch (_: Exception) {
            Read.Unreadable
        }
    }

    fun write(record: Record) {
        directory.mkdirs()
        FileOutputStream(next).use { out ->
            out.write(encode(record))
            out.fd.sync()
        }
        Files.move(next.toPath(), file.toPath(), StandardCopyOption.ATOMIC_MOVE, StandardCopyOption.REPLACE_EXISTING)
        try {
            // The rename itself reaches the disk with the directory.
            FileChannel.open(directory.toPath(), StandardOpenOption.READ).use { it.force(true) }
        } catch (_: IOException) {
        }
    }

    /** Sets an unreadable file aside, on the owner's word: the next pairing starts from nothing. */
    fun discard() {
        next.delete()
        file.delete()
    }

    internal companion object {
        const val NAME = "pairing.json"

        /** The record's version. 2 gave a leaving entry its end (`since`, `tries`); a record of version 1 is still read. */
        const val VERSION = "2"

        private fun text(value: String): Json = Json.Text(value)

        private fun flag(value: Boolean): Json = text(if (value) "yes" else "no")

        private fun reach(reach: Reach): Map<String, Json> =
            mapOf("url" to text(reach.url), "pinned" to flag(reach.pinned), "leaf" to text(reach.leaf.text))

        fun encode(record: Record): ByteArray {
            val members = LinkedHashMap<String, Json>()
            members["v"] = text(VERSION)
            record.pairing?.let {
                members["pairing"] = Json.Obj(
                    reach(it.reach) + mapOf(
                        "device" to text(it.device), "name" to text(it.name), "keys" to text(it.keys),
                        "code" to text(it.code), "credential" to text(it.credential),
                    ),
                )
            }
            members["leaving"] = Json.Arr(
                record.leaving.map {
                    Json.Obj(
                        reach(it.reach) + mapOf(
                            "device" to text(it.device), "keys" to text(it.keys),
                            "since" to text(it.since.toString()), "tries" to text(it.tries.toString()),
                        ),
                    )
                },
            )
            members["ended"] = text(record.ended?.name.orEmpty())
            members["renewed"] = flag(record.renewed)
            return buildString { write(Json.Obj(members)) }.toByteArray(Charsets.UTF_8)
        }

        private fun StringBuilder.write(value: Json) {
            when (value) {
                is Json.Text -> quote(value.value)
                is Json.Arr -> value.values.joinTo(this, ",", "[", "]") { buildString { write(it) } }
                is Json.Obj -> value.members.entries.joinTo(this, ",", "{", "}") { (name, one) ->
                    buildString {
                        quote(name)
                        append(':')
                        write(one)
                    }
                }
                else -> throw IllegalStateException("the record holds strings, lists and objects")
            }
        }

        private fun StringBuilder.quote(text: String) {
            append('"')
            for (c in text) {
                if (c == '"' || c == '\\' || c < ' ' || c > '~') append("\\u").append(c.code.toString(16).padStart(4, '0')) else append(c)
            }
            append('"')
        }

        /** Reads a record strictly: every member there, none besides, each of its form. Anything else throws. */
        fun decode(bytes: ByteArray): Record {
            val all = members(Json.parse(bytes), setOf("v", "leaving", "ended", "renewed"), setOf("pairing"))
            // Version 1 had no end for a leaving entry: its entries are read without one, and get theirs at the next
            // start. Version 2 has both members, always.
            val version = string(all, "v")
            require(version == VERSION || version == "1") { "a record of another version" }
            val end = if (version == VERSION) setOf("since", "tries") else emptySet()
            val pairing = all["pairing"]?.let { value ->
                val one = members(value, REACH + setOf("device", "name", "keys", "code", "credential"))
                Pairing(
                    reach(one), id(string(one, "device")), string(one, "name"), keys(string(one, "keys")),
                    string(one, "code"), string(one, "credential"),
                )
            }
            val leaving = (all.getValue("leaving") as Json.Arr).values.map { value ->
                val one = members(value, REACH + setOf("device", "keys") + end)
                Leaving(
                    reach(one), id(string(one, "device")), keys(string(one, "keys")),
                    since = if (end.isEmpty()) 0 else count(string(one, "since")),
                    tries = if (end.isEmpty()) 0 else count(string(one, "tries")).toInt(),
                )
            }
            val ended = string(all, "ended").let { name -> if (name.isEmpty()) null else Ended.valueOf(name) }
            return Record(pairing, leaving, ended, yes(all, "renewed"))
        }

        private val REACH = setOf("url", "pinned", "leaf")

        private fun members(value: Json, names: Set<String>, optional: Set<String> = emptySet()): Map<String, Json> {
            val members = (value as Json.Obj).members
            require(members.keys.all { it in names || it in optional } && names.all { it in members }) { "not the record's members" }
            return members
        }

        private fun string(members: Map<String, Json>, name: String): String = (members.getValue(name) as Json.Text).value

        private fun yes(members: Map<String, Json>, name: String): Boolean = when (string(members, name)) {
            "yes" -> true
            "no" -> false
            else -> throw IllegalArgumentException("neither yes nor no")
        }

        private fun reach(members: Map<String, Json>): Reach {
            val url = string(members, "url")
            Origin.parse(url)
            return Reach(url, yes(members, "pinned"), Leaf.parse(string(members, "leaf")))
        }

        /** A count or a time in seconds: digits alone, as [Long.toString] writes them, and no more than a time takes. */
        private fun count(text: String): Long {
            require(text.length in 1..12 && text.all { it in '0'..'9' } && (text == "0" || text[0] != '0')) { "not a count" }
            return text.toLong().also { require(it <= Int.MAX_VALUE) { "not a count" } }
        }

        private fun id(text: String): String = text.also { require(DEVICE.matches(it)) { "not a device id" } }

        private fun keys(text: String): String =
            text.also { require(it.length in 1..32 && it.all { c -> c in 'a'..'z' || c in '0'..'9' }) { "not a key id" } }

        /** A device id as the server writes one: a ULID. */
        internal val DEVICE = Regex("^[0-9A-HJKMNP-TV-Z]{26}$")
    }
}
