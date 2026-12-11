// The shared core: the end-to-end encrypted channel to Muster, and the API client. Kotlin Multiplatform, so an iPhone app can reuse it later by
// adding iOS targets with their own Crypto and Transport (CryptoKit, URLSession).
plugins {
    alias(libs.plugins.kotlin.multiplatform)
    alias(libs.plugins.kotlin.serialization)
}

kotlin {
    jvmToolchain(21)
    jvm {
        compilerOptions { jvmTarget.set(org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17) }
    }
    sourceSets {
        commonMain.dependencies {
            api(libs.coroutines.core)
            api(libs.serialization.json)
            api(libs.okio)
        }
        jvmMain.dependencies {
            api(libs.okhttp)
            implementation(libs.bouncycastle)
        }
        jvmTest.dependencies {
            implementation(kotlin("test-junit"))
            implementation(libs.coroutines.test)
        }
    }
}

// The interop tests start a real Muster server built from the Go code in the repo root.
tasks.withType<Test>().configureEach {
    systemProperty("muster.repo", rootProject.projectDir.parentFile.absolutePath)
    testLogging { events("failed"); exceptionFormat = org.gradle.api.tasks.testing.logging.TestExceptionFormat.FULL }
}
