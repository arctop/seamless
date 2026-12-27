package com.arctop.seamless.phone.core

/** Why something was refused. The screen words follow from it; a test holds every refused vector to its own. */
enum class Fault {
    /** Not JSON as RFC 8259 has it, or something stands before or after the object. */
    SYNTAX,

    /** Bytes that are no UTF-8 text. */
    UTF8,

    /** Half of a surrogate pair: no character at all. */
    SURROGATE,

    /** Two members of one object have the same name. */
    DUPLICATE,

    /** A number no double holds. */
    NUMBER,

    /** Lists and objects nest too deeply. */
    DEPTH,

    /** A version of the form this app does not know. A newer app may. */
    VERSION,

    /** A member this app does not know, and so could not show. */
    UNKNOWN_MEMBER,

    /** A member the form has is not there. */
    MISSING_MEMBER,

    /** A value of another type than the form has. */
    TYPE,

    /** A value the form does not allow in this place. */
    VALUE,

    /** A decision this app does not sign, or not on this item, or not with these choices. */
    DECISION,

    /** The server's answer says something else than what was shown. */
    ANSWER,
}

/**
 * Something this app does not take. It is refused whole: nothing of it is shown and nothing is signed.
 *
 * The message says where and what was wanted, and never repeats the refused text: it may end up in a log.
 */
class Refused(val fault: Fault, message: String) : Exception(message)
