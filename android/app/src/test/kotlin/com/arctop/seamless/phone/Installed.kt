package com.arctop.seamless.phone

import android.Manifest
import android.app.Application
import android.content.pm.PackageManager
import androidx.test.core.app.ApplicationProvider
import org.junit.rules.ExternalResource
import org.robolectric.Shadows.shadowOf

/**
 * What Android does as it installs the app: a permission nobody is asked about is granted, when the manifest asks for
 * it. Robolectric grants none, and the activity does not start without this one.
 */
internal class Installed : ExternalResource() {
    override fun before() = grant()

    companion object {
        fun grant() {
            val app = ApplicationProvider.getApplicationContext<Application>()
            val asked = app.packageManager.getPackageInfo(app.packageName, PackageManager.GET_PERMISSIONS).requestedPermissions.orEmpty()
            asked.filter { it == Manifest.permission.HIDE_OVERLAY_WINDOWS }.forEach { shadowOf(app).grantPermissions(it) }
        }
    }
}
