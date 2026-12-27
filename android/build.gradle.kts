plugins {
    // Kotlin's own plugin comes with these two: `:core` applies it by its id.
    alias(libs.plugins.android.application) apply false
    alias(libs.plugins.kotlin.compose) apply false
}

// The one tool that is another file on another system, and Gradle fetches only this system's. This names all three, so
// that a run that writes the checksums anywhere writes them for CI's Linux too (README.md, "A new library").
val aapt2 = configurations.register("aapt2OfEverySystem") {
    isCanBeConsumed = false
    isTransitive = false
}
dependencies {
    for (system in listOf("linux", "osx", "windows")) {
        add(aapt2.name, variantOf(libs.aapt2) { classifier(system) })
    }
}
tasks.register("fetchForEverySystem") {
    group = "verification"
    description = "Fetches the tool that differs between systems, for all of them."
    val files = aapt2.map { it.incoming.files }
    inputs.files(files)
    doLast { files.get().forEach { logger.lifecycle(it.name) } }
}
