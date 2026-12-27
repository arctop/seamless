package com.arctop.seamless.phone.lock

import com.arctop.seamless.phone.session.RecordFile
import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.nio.file.Files
import java.nio.file.StandardCopyOption

/**
 * The owner's choice to go without the app lock, in the folder no backup takes. The file is there only while the lock
 * is off, and it names the pairing it is for: a phone that is paired again is another device to the server, and starts
 * with the lock on even if an old file were left behind.
 *
 * Everything that is not that one line, whole, means on: no file, one that cannot be read, half a line, more than one.
 */
internal class ChoiceFile(private val directory: File) {
    private val file = File(directory, NAME)
    private val next = File(directory, "$NAME.new")

    /** The device id of the pairing the lock is off for, or null. */
    fun read(): String? = try {
        next.delete()
        if (file.length() > MOST) null else LINE.matchEntire(file.readText())?.groupValues?.get(1)
    } catch (_: IOException) {
        null
    } catch (_: SecurityException) {
        null
    }

    /** Turns it off for [device]: whole or not at all, as the pairing's record is written. Throws [IOException]. */
    fun write(device: String) {
        directory.mkdirs()
        FileOutputStream(next).use { out ->
            out.write("off $device\n".toByteArray())
            out.fd.sync()
        }
        Files.move(next.toPath(), file.toPath(), StandardCopyOption.ATOMIC_MOVE, StandardCopyOption.REPLACE_EXISTING)
    }

    /** Back to on. False when the file would not go: the next start of the app may find it. */
    fun forget(): Boolean = try {
        Files.deleteIfExists(file.toPath())
        true
    } catch (_: IOException) {
        false
    }

    internal companion object {
        const val NAME = "lock"
        private const val MOST = 64L
        private val LINE = Regex("^off (" + RecordFile.DEVICE.pattern.removeSurrounding("^", "$") + ")\n$")
    }
}
