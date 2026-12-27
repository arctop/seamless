import org.jetbrains.kotlin.gradle.dsl.JvmTarget

// What a phone must do with bytes: read them strictly, hash them, write the messages its keys sign. Plain Kotlin on
// the JVM: no Android in it, and no library but Kotlin's own.
plugins {
    // Both are on the class path already, with the Android plugin (../build.gradle.kts). Lint is here so that the app's
    // run judges this code too: it runs on Android 11, whose Java library is smaller than the one it is compiled with.
    id("org.jetbrains.kotlin.jvm")
    id("com.android.lint")
}

kotlin {
    compilerOptions {
        jvmTarget = JvmTarget.JVM_17
        freeCompilerArgs.add("-Xjdk-release=17")
        allWarningsAsErrors = true
    }
}

java {
    sourceCompatibility = JavaVersion.VERSION_17
    targetCompatibility = JavaVersion.VERSION_17
}

lint {
    abortOnError = true
    warningsAsErrors = true
}

dependencies {
    testImplementation(libs.junit)
}

tasks.test {
    // The server's own files, where its tests write them: never a copy (src/test/.../Vectors.kt).
    val vectors = rootDir.resolve("../internal/phonemsg/testdata/vectors").canonicalFile
    inputs.dir(vectors).withPropertyName("vectors").withPathSensitivity(PathSensitivity.RELATIVE)
    systemProperty("seamless.vectors", vectors.path)
    testLogging {
        events("failed", "skipped")
        exceptionFormat = org.gradle.api.tasks.testing.logging.TestExceptionFormat.FULL
    }
}
