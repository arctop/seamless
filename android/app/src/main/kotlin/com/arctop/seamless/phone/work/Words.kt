package com.arctop.seamless.phone.work

import androidx.compose.runtime.Composable
import androidx.compose.ui.graphics.Color
import com.arctop.seamless.phone.api.Row
import com.arctop.seamless.phone.home.Desk
import com.arctop.seamless.phone.home.Times
import com.arctop.seamless.phone.ui.LocalPalette
import com.arctop.seamless.phone.ui.folded
import com.arctop.seamless.phone.ui.iso

// The app's own words on the Work tab, and what they lean on. They are the console's: the same group has one name on
// the desk and here. A group or a state this app does not know is drawn by its own name, never left out.

internal fun planGroup(state: String): String = when (state) {
    "needs_you" -> "Needs you"
    "in_progress" -> "In progress"
    "stalled" -> "Stalled"
    "ready" -> "Ready"
    "shipped" -> "Shipped"
    else -> iso(state)
}

internal fun taskGroup(group: String): String = when (group) {
    "needs" -> "Needs you"
    "proposed" -> "Waiting for your approval"
    "inprogress" -> "In progress"
    "ready" -> "Ready"
    "blocked" -> "Blocked"
    "waiting" -> "Waiting on others"
    "closed" -> "Recently closed"
    else -> iso(group)
}

internal fun lane(key: String): String = when (key) {
    "now" -> "Now"
    "next" -> "Next"
    "then" -> "Then"
    "done" -> "Done"
    else -> iso(key)
}

internal fun scopeName(project: String): String = project.ifEmpty { "the global scope" }

internal fun some(count: Int, one: String, more: String): String = if (count == 1) "1 $one" else "$count $more"

/** The counts a list states, in the order given, without the ones at nothing: "1 needs you, 3 ready". */
internal fun tallied(counts: Map<String, Int>, words: List<Pair<String, String>>): String = words.mapNotNull { (key, word) ->
    val count = counts[key] ?: 0
    if (count == 0) null else if (key == "needs_you" && count > 1) "$count need you" else "$count $word"
}.joinToString(", ")

/** A handed text inside a sentence of the app's: set apart, and shortened where it is long, which it then says. */
internal fun brief(text: String, most: Int = 160): String {
    val (first, more) = folded(text, most)
    return iso(first) + if (more > 0) " ... and $more more characters" else ""
}

internal const val OWNER = "owner"

/** The states the board calls the owner's to settle, whoever's gate it is: to approve, or a claim that nobody holds. */
private val OWNERS = setOf("proposed", "claim-lapsed", "unclaimed")

/** The color of a state. Amber is what waits on the owner and nothing else; every state has its word beside it. */
@Composable
internal fun inkOf(word: Word, onOwner: Boolean): Color {
    val palette = LocalPalette.current
    return when {
        onOwner || word.key in OWNERS -> palette.wait
        word.key == "ready" || word.key == "done" -> palette.ok
        word.key == "in-progress" -> palette.brand
        else -> palette.muted
    }
}

/**
 * Who holds a task, and until when: "held by cc/1a2b, 12m left". A claim that ran out holds nothing any more, and it is
 * the server that says so: a holder renews its claim, so a lease that ended since this was read says nothing of it.
 *
 * @param live null when the server does not say, as one of an earlier release does not of a plan's steps: then the
 * lease's end decides.
 */
internal fun heldBy(holder: Session?, live: Boolean?, lease: String, now: Long): String {
    if (holder == null) return ""
    val left = Times.left(lease, now)
    val over = left == "ran out"
    return if (live == false || live == null && over) "was held by ${iso(holder.name)}, whose claim ran out" else {
        "held by " + iso(holder.name) + if (left.isEmpty() || over) "" else ", $left"
    }
}

/** A task that holds another up, by its title, and by its project where that is not the one the line stands in. */
internal fun needed(ref: TaskRef, project: String): String = brief(ref.title, 80) + elsewhere(ref, project).let { if (it.isEmpty()) "" else " ($it)" }

/** Where a task is, when it is not in [project]: "in example-site". Empty when it is, and when the server names none. */
internal fun elsewhere(ref: TaskRef, project: String? = null): String {
    if (ref.project.isEmpty()) return ""
    val there = if (ref.project == GLOBAL) "" else ref.project
    return if (there == project) "" else "in " + if (there.isEmpty()) scopeName(there) else iso(there)
}

/** What stands in a locked project and holds a task up: names, and how many. */
internal fun lockedIn(names: List<String>): String = names.groupingBy { it }.eachCount()
    .map { (name, count) -> some(count, "task", "tasks") + " in the locked project " + iso(name) }.joinToString(", ")

/**
 * What of Home's list the server says this is: the item its decision screen opens. Null when nothing waits there, and
 * when the list this phone holds does not have it.
 */
internal fun Desk.waits(item: String): Row.Whole? = if (item.isEmpty()) null else shelf.row(item)
