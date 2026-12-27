package com.arctop.seamless.phone.wake

/** A push service on this phone. */
data class Service(
    val kind: Kind,
    /** What the glue finds it by: the package of the app that is woken for. */
    val id: String,
    /** Its name, as that app gives it. */
    val name: String,
) {
    /** [word] is the kind as the server's API names it. */
    enum class Kind(val word: String) {
        /** Google's push, through Google Play services. */
        Google("fcm"),

        /** An app the owner installed to be woken through (a UnifiedPush distributor). */
        Distributor("unifiedpush"),
    }
}

/**
 * The way to this phone's push services: all that a library does for this package. Nothing here waits for an answer:
 * what a service has to say comes back through [Wakes.endpoint], [Wakes.refused], [Wakes.gone], [Wakes.sealed] or
 * [Wakes.opened], each with the name of the registration it is about.
 */
interface Waker {
    /** The push services there are now, in any order. */
    fun services(): List<Service>

    /**
     * Asks [service] for an endpoint made for [serverKey], the server's public key (a web push client's
     * applicationServerKey). [registration] names what is asked for. Asked again with the same name, it is the same
     * registration.
     */
    fun ask(service: Service, registration: String, serverKey: String, keys: PushKeys)

    /** Gives [registration] back: the endpoint made for it wakes nobody any more. */
    fun leave(registration: String)
}

/** A build without a push library: there is no service, and the phone looks every 15 minutes. */
internal object NoWaker : Waker {
    override fun services(): List<Service> = emptyList()
    override fun ask(service: Service, registration: String, serverKey: String, keys: PushKeys) = Unit
    override fun leave(registration: String) = Unit
}
