package com.arctop.seamless.phone

import android.app.Activity
import android.app.Application
import android.app.Instrumentation
import android.content.Context
import android.os.Bundle
import android.util.Log
import org.junit.runner.JUnitCore
import org.junit.runner.Request

/**
 * The runner of the tests that need a phone or an emulator. It is JUnit and nothing else: no test library is on the
 * list of what this app is built from.
 *
 *     adb shell am instrument -w -e class com.arctop.seamless.phone.OnDeviceTest#keystore <test package>/com.arctop.seamless.phone.Rig
 *
 * `class` names one class, or one method of it after a #; without it the tests of [OnDeviceTest] that need no server
 * run. Anything else given with -e is the test's to read ([arguments]).
 */
class Rig : Instrumentation() {
    override fun onCreate(arguments: Bundle?) {
        Rig.arguments = arguments ?: Bundle()
        instance = this
        start()
    }

    /**
     * The app under test starts without its own process class: a test makes the pairing half itself, so that there
     * is one of it and not two on the same record.
     */
    override fun newApplication(cl: ClassLoader?, className: String?, context: Context?): Application =
        super.newApplication(cl, Application::class.java.name, context)

    override fun onStart() {
        val all = OnDeviceTest::class.java.name
        val wanted = arguments.getString("class") ?: "$all#keystore,$all#untouched"
        var failures = 0
        var run = 0
        for (one in wanted.split(',')) {
            val type = context.classLoader.loadClass(one.substringBefore('#'))
            val request = if ('#' in one) Request.method(type, one.substringAfter('#')) else Request.aClass(type)
            val result = JUnitCore().run(request)
            run += result.runCount
            failures += result.failureCount
            for (failure in result.failures) say("FAILED ${failure.testHeader}: ${failure.trace}")
        }
        val passed = failures == 0 && run > 0
        say(if (passed) "OK ($run tests)" else "FAILURES: $failures of $run")
        val results = Bundle()
        results.putString(REPORT_KEY_STREAMRESULT, said.toString())
        finish(if (passed) Activity.RESULT_OK else Activity.RESULT_CANCELED, results)
    }

    companion object {
        lateinit var instance: Rig
        var arguments: Bundle = Bundle()
        private val said = StringBuffer()

        /** A line for whoever runs the tests: in the result, and in the log under the tag keysrig. */
        fun say(line: String) {
            Log.i("keysrig", line)
            said.append(line).append('\n')
        }
    }
}
