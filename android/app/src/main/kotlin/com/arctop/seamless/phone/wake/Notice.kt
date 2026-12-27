package com.arctop.seamless.phone.wake

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import com.arctop.seamless.phone.MainActivity
import com.arctop.seamless.phone.R

/**
 * The one notification: something waits. Its words are fixed, so it says the same whatever waits, on a locked screen
 * too, and there is one of it however often the phone is woken. It opens the app, and nothing is decided from it: it
 * has no button, takes no reply and covers no screen.
 */
internal class Notice(private val context: Context) {
    private val manager: NotificationManager = context.getSystemService(NotificationManager::class.java)

    /** Whether Android shows what this app posts: the permission, and the owner's own setting for the channel. */
    fun allowed(): Boolean = manager.areNotificationsEnabled() &&
        manager.getNotificationChannel(CHANNEL)?.importance != NotificationManager.IMPORTANCE_NONE

    /** Makes the channel. Android keeps what the owner changed in its settings when it is made again. */
    fun prepare() = manager.createNotificationChannel(
        // High: an access request is over after 15 minutes.
        NotificationChannel(CHANNEL, "Something waits", NotificationManager.IMPORTANCE_HIGH).apply {
            description = "Says that something waits on you, and nothing about it. It opens the app: nothing is decided from it."
            lockscreenVisibility = Notification.VISIBILITY_PRIVATE
        },
    )

    fun post() {
        prepare()
        manager.notify(ID, words().setPublicVersion(words().build()).build())
    }

    fun clear() = manager.cancel(ID)

    private fun words(): Notification.Builder = Notification.Builder(context, CHANNEL)
        .setSmallIcon(R.drawable.ic_wake)
        .setContentTitle(TITLE)
        .setContentText(TEXT)
        .setVisibility(Notification.VISIBILITY_PRIVATE)
        .setContentIntent(open())
        .setAutoCancel(true)

    /** Starts the app's one activity, by its name, with nothing in it; nobody can add anything to it later. */
    private fun open(): PendingIntent = PendingIntent.getActivity(
        context, 0,
        Intent(context, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP),
        PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
    )

    companion object {
        const val CHANNEL = "waits"
        const val ID = 1
        const val TITLE = "Something waits on you"
        const val TEXT = "Open the app to see what it is."
    }
}
