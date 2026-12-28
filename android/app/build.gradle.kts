import com.android.build.api.artifact.SingleArtifact
import javax.xml.parsers.DocumentBuilderFactory
import org.jetbrains.kotlin.gradle.dsl.JvmTarget
import org.w3c.dom.Element

plugins {
    alias(libs.plugins.android.application)
    alias(libs.plugins.kotlin.compose)
}

/** A name the owner chooses once (gradle.properties). */
fun chosen(name: String): String = providers.gradleProperty("seamless.phone.$name").get()

/** A release's version, which its tag gives (scripts/release/android-build.sh). Any other build has none. */
fun tagged(name: String): String? = providers.gradleProperty("seamless.phone.version.$name").orNull

android {
    namespace = "com.arctop.seamless.phone"
    compileSdk = 37

    defaultConfig {
        // 30: keys that a biometric must release at every use (KeyGenParameterSpec.setUserAuthenticationParameters).
        minSdk = 30
        targetSdk = 37
        versionCode = tagged("code")?.toInt() ?: 1
        versionName = tagged("name") ?: "0.0.0-dev"
        resValue("string", "app_name", chosen("name"))
        // The tests that need a phone or an emulator (src/androidTest) bring their own runner: JUnit and nothing else.
        testInstrumentationRunner = "com.arctop.seamless.phone.Rig"
    }

    // One app, told apart by who signs it and by how it is woken: `play` for Google Play, `free` for the APK beside
    // the release, with nothing of Google's in it (checkLibraries below).
    flavorDimensions += "store"
    productFlavors {
        create("play") {
            dimension = "store"
            applicationId = chosen("id.play")
        }
        create("free") {
            dimension = "store"
            applicationId = chosen("id.free")
        }
    }

    buildTypes {
        // Beside a released app, never in its place. A release has no signing here: the key is not in this repository.
        debug { applicationIdSuffix = ".debug" }
        // The commit is in the tag, not in the APK, where it would depend on how the source was fetched.
        release { vcsInfo.include = false }
    }

    // The scenes of a debug build answer the Work tab and the Diary with the server's golden answers (WorkServer.kt),
    // which its own tests write: never a copy, and in no release.
    sourceSets.named("debug") { resources.directories += rootDir.resolve("../internal/ownerapi/golden").canonicalPath }

    // The libraries' own native code, as they ship it: stripped only where an NDK is installed, it would make one
    // source two APKs (RELEASE.md, "One source, one APK").
    packaging { jniLibs.keepDebugSymbols += "**/*.so" }

    buildFeatures {
        buildConfig = true
        compose = true
        resValues = true
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    // A list of the libraries that only Google can read. The APK beside the release does not carry one.
    dependenciesInfo { includeInApk = false }

    testOptions {
        unitTests {
            isIncludeAndroidResources = true
            // The server's own files, where its tests write them (src/test/.../Vectors.kt): never a copy.
            all {
                for (server in listOf("phonemsg/testdata/vectors", "ownerapi/golden", "push/testdata", "qr/testdata")) {
                    it.inputs.dir(rootDir.resolve("../internal/$server").canonicalFile).withPropertyName(server)
                        .withPathSensitivity(PathSensitivity.RELATIVE)
                }
            }
        }
    }

    lint {
        abortOnError = true
        warningsAsErrors = true
        checkDependencies = true
        // These turn red when somebody else publishes something, not when this code changes.
        disable += setOf("AndroidGradlePluginVersion", "GradleDependency", "NewerVersionAvailable", "OldTargetApi")
    }
}

kotlin {
    compilerOptions {
        jvmTarget = JvmTarget.JVM_17
        allWarningsAsErrors = true
    }
}

configurations.configureEach {
    // Brought along, and no class this app loads refers to them. The first is five old support libraries that
    // androidx.dynamicanimation still names. The second is one interface, for callers of futures.
    exclude(group = "androidx.legacy", module = "legacy-support-core-utils")
    exclude(group = "com.google.guava", module = "listenablefuture")
}

dependencies {
    implementation(project(":core"))
    implementation(platform(libs.compose.bom))
    implementation(libs.activity.compose)
    implementation(libs.compose.foundation)
    // Reads the QR code on the server's page: the decoder alone. The camera is the platform's own.
    implementation(libs.zxing)
    // Not asked for, but brought by the above in several versions: one is chosen here, by name.
    constraints { libs.bundles.held.app.get().forEach { implementation(it) } }

    // A screen is tested on the JVM: no phone and no emulator.
    testImplementation(platform(libs.compose.bom))
    testImplementation(libs.bundles.screen.tests)
    constraints { libs.bundles.held.tests.get().forEach { testImplementation(it) } }

    // On a phone or an emulator: the keystore, the prompt and Android's own TLS (src/androidTest).
    androidTestImplementation(libs.junit)
}

// ---------------------------------------------------------------------------------------------------------------------
// What every variant is held to. `check` runs these, and no APK or bundle is assembled without them.

/** The merged manifest, as it ships: what the libraries added is in it. */
abstract class CheckManifest : DefaultTask() {
    @get:InputFile
    @get:PathSensitive(PathSensitivity.NONE)
    abstract val manifest: RegularFileProperty

    @get:InputFile
    @get:PathSensitive(PathSensitivity.NONE)
    abstract val extractionRules: RegularFileProperty

    @get:Input
    abstract val launcher: Property<String>

    @get:Input
    abstract val permissions: SetProperty<String>

    @get:Input
    abstract val debuggable: Property<Boolean>

    private fun Element.all(tag: String): List<Element> =
        getElementsByTagName(tag).let { nodes -> List(nodes.length) { nodes.item(it) as Element } }

    private fun Element.android(name: String): String =
        getAttributeNS("http://schemas.android.com/apk/res/android", name)

    private fun read(file: RegularFileProperty): Element = DocumentBuilderFactory.newInstance()
        .apply { isNamespaceAware = true }.newDocumentBuilder().parse(file.get().asFile).documentElement

    @TaskAction
    fun check() {
        val wrong = mutableListOf<String>()
        fun want(right: Boolean, what: String) {
            if (!right) wrong += what
        }

        val root = read(manifest)
        val app = root.all("application").single()
        val attributes = mapOf(
            "allowBackup" to "false",
            "dataExtractionRules" to "@xml/data_extraction_rules",
            "fullBackupContent" to "false",
            "networkSecurityConfig" to "@xml/network_security_config",
            "usesCleartextTraffic" to "false",
        )
        for ((name, value) in attributes) want(app.android(name) == value, "application: $name is not \"$value\"")
        want(app.android("debuggable") == if (debuggable.get()) "true" else "", "application: debuggable is wrong")

        val components = listOf("activity", "activity-alias", "service", "receiver", "provider").flatMap { app.all(it) }
        for (component in components) {
            val name = component.android("name")
            if (name == launcher.get()) continue
            want(component.android("exported") == "false", "$name: exported, or silent about it")
        }
        val main = components.filter { it.android("name") == launcher.get() }
        want(main.size == 1 && main.single().tagName == "activity", "${launcher.get()}: not one activity")
        want(main.all { it.android("launchMode") in listOf("singleTask", "2") }, "${launcher.get()}: not in a task of its own")
        val filters = main.flatMap { it.all("intent-filter") }
        val takes = filters.flatMap { it.all("action") + it.all("category") }.map { it.android("name") }
        want(
            filters.size == 1 && takes == listOf("android.intent.action.MAIN", "android.intent.category.LAUNCHER"),
            "${launcher.get()}: takes more than a start from the launcher",
        )
        want(app.all("data").isEmpty(), "an intent filter names data: this app has no URL scheme")

        val asked = root.all("uses-permission") + root.all("uses-permission-sdk-23")
        for (one in asked.map { it.android("name") }) {
            want(one in permissions.get(), "the permission $one: not one this app has a reason for")
        }
        for (one in permissions.get() - asked.map { it.android("name") }.toSet()) {
            want(false, "the permission $one: listed in store/permissions.txt, and not asked for")
        }

        val rules = read(extractionRules)
        want(rules.all("include").isEmpty(), "data extraction rules: something is included")
        val domains = listOf("root", "file", "database", "sharedpref", "external")
            .flatMap { if (it == "external") listOf(it) else listOf(it, "device_$it") }.toSet()
        for (section in listOf("cloud-backup", "device-transfer")) {
            val out = rules.all(section).flatMap { it.all("exclude") }
                .filter { it.getAttribute("path") == "." }.map { it.getAttribute("domain") }.toSet()
            want(out == domains, "data extraction rules: $section does not exclude everything")
        }
        if (wrong.isNotEmpty()) {
            throw GradleException("The manifest is not what this app promises:\n" + wrong.joinToString("\n"))
        }
    }
}

/**
 * The libraries in the APK, by group: a new one is a decision, made here. Nobody's analytics, crash reports, ads or
 * Firebase are on the list, for either build. The free build has nothing of Google's services; what the store's build
 * may have beyond it is [more].
 */
abstract class CheckLibraries : DefaultTask() {
    @get:Input
    abstract val libraries: SetProperty<String>

    @get:Input
    abstract val allowed: SetProperty<String>

    /** The text the app shows with the terms of every library in it. */
    @get:InputFile
    @get:PathSensitive(PathSensitivity.NONE)
    abstract val licenses: RegularFileProperty

    @TaskAction
    fun check() {
        val text = licenses.get().asFile.readText()
        val silent = allowed.get().filter { "\n- $it: " !in text }
        if (silent.isNotEmpty()) {
            throw GradleException("res/raw/licenses.txt says nothing of: ${silent.sorted().joinToString()}")
        }
        val other = libraries.get().filter { library ->
            allowed.get().none { library.startsWith("$it:") || library.startsWith("$it.") }
        }
        if (other.isNotEmpty()) {
            throw GradleException("Libraries nobody decided on:\n" + other.sorted().joinToString("\n"))
        }
    }
}

/** A release has the names the owner chose, or it is not built. */
abstract class CheckNames : DefaultTask() {
    @get:Input
    abstract val names: ListProperty<String>

    @TaskAction
    fun check() {
        val open = names.get().filter { it.startsWith("com.example") || "placeholder" in it }
        if (open.isNotEmpty()) {
            throw GradleException("A release needs the owner's names in gradle.properties; still placeholders: $open")
        }
    }
}

/** Every module in a resolved graph, as group:name. */
fun modules(root: ResolvedComponentResult): Set<String> {
    val seen = mutableSetOf<ResolvedComponentResult>()
    val open = ArrayDeque(listOf(root))
    while (open.isNotEmpty()) {
        val one = open.removeFirst()
        if (!seen.add(one)) continue
        open += one.dependencies.filterIsInstance<ResolvedDependencyResult>().map { it.selected }
    }
    return seen.mapNotNull { it.id as? ModuleComponentIdentifier }.map { "${it.group}:${it.module}" }.toSet()
}

val librariesOfEveryBuild = setOf("androidx", "com.google.zxing", "org.jetbrains", "org.jspecify")
val librariesOfThePlayBuild = emptySet<String>()

val listedPermissions = providers.fileContents(rootProject.layout.projectDirectory.file("store/permissions.txt")).asText

androidComponents {
    onVariants { variant ->
        val name = variant.name.replaceFirstChar(Char::uppercase)
        val manifest = tasks.register<CheckManifest>("checkManifest$name") {
            group = "verification"
            description = "Holds the ${variant.name} manifest to what this app promises."
            manifest = variant.artifacts.get(SingleArtifact.MERGED_MANIFEST)
            extractionRules = layout.projectDirectory.file("src/main/res/xml/data_extraction_rules.xml")
            launcher = variant.namespace.map { "$it.MainActivity" }
            debuggable = variant.buildType == "debug"
            // The one list, each line with its reason. The release holds the finished files to it as well.
            permissions = variant.applicationId.zip(listedPermissions) { id, list ->
                list.lines().map { it.substringBefore('#').trim() }.filter { it.isNotEmpty() }
                    .map { it.replace("{id}", id) }.toSet()
            }
        }
        val libraries = tasks.register<CheckLibraries>("checkLibraries$name") {
            group = "verification"
            description = "Holds the ${variant.name} libraries to the ones that were decided on."
            libraries = variant.runtimeConfiguration.incoming.resolutionResult.rootComponent.map(::modules)
            licenses = layout.projectDirectory.file("src/main/res/raw/licenses.txt")
            allowed = librariesOfEveryBuild + if (variant.flavorName == "play") librariesOfThePlayBuild else emptySet()
        }
        val names = tasks.register<CheckNames>("checkNames$name") {
            group = "verification"
            description = "Refuses the ${variant.name} build while its names are placeholders."
            names = listOf(chosen("id.play"), chosen("id.free"), chosen("name"))
        }
        tasks.named("check") { dependsOn(manifest, libraries) }
        for (made in listOf("assemble$name", "bundle$name", "package$name")) {
            tasks.matching { it.name == made }.configureEach {
                dependsOn(manifest, libraries)
                if (variant.buildType != "debug") dependsOn(names)
            }
        }
    }
}

// The Android plugin's own bundletool, for scripts/release/android.sh, which signs the bundle's code (code transparency)
// with a key that no build is given. Each jar has passed gradle/verification-metadata.xml.
tasks.register("bundletoolClasspath") {
    description = "Writes the classpath that runs the Android plugin's bundletool."
    val jars = rootProject.buildscript.configurations.named("classpath").map { it.incoming.files }
    val list = layout.buildDirectory.file("bundletool.classpath")
    inputs.files(jars)
    outputs.file(list)
    doLast { list.get().asFile.writeText(jars.get().joinToString(File.pathSeparator)) }
}
