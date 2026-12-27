package com.arctop.seamless.phone.wake

import android.app.job.JobInfo
import android.app.job.JobParameters
import android.app.job.JobScheduler
import android.app.job.JobService
import android.content.ComponentName
import android.content.Context
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch

/**
 * What asks Android to run [LookJob] now and then, on a network alone.
 *
 * "Every 15 minutes" is the least Android takes for a job, and a wish. It runs one somewhere inside each period, so two
 * looks can lie almost half an hour apart. While the phone lies still with its screen off it waits for a window that
 * Android opens less and less often, up to hours apart; an app that was not opened for days gets a few runs a day, or
 * one; battery saver holds jobs back, and a forced stop ends them until the app is opened. A restart of the phone ends
 * the job as well, until the app is opened: to outlive it, the app would have to ask for RECEIVE_BOOT_COMPLETED.
 */
internal class Alarm(private val context: Context) {
    private val jobs: JobScheduler = context.getSystemService(JobScheduler::class.java)

    fun every(millis: Long) {
        // Asked for again, a job's period would start again: an app opened often would never look.
        if (jobs.getPendingJob(ID)?.intervalMillis == millis) return
        jobs.schedule(
            JobInfo.Builder(ID, ComponentName(context, LookJob::class.java))
                .setPeriodic(millis)
                .setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY)
                .build(),
        )
    }

    fun stop() = jobs.cancel(ID)

    companion object {
        const val ID = 1
    }
}

/** Android's own scheduler runs it, and nobody else can: it is not exported, and asks for the system's permission. */
class LookJob : JobService() {
    private var running: Job? = null

    override fun onStartJob(params: JobParameters): Boolean {
        val wakes = Wakes.here ?: return false
        running = wakes.scope.launch {
            wakes.due()
            jobFinished(params, false)
        }
        return true
    }

    /** The network went away, or the time ran out: the next period comes by itself. */
    override fun onStopJob(params: JobParameters): Boolean {
        running?.cancel()
        return false
    }
}
