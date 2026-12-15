plugins {
    alias(libs.plugins.android.application)
    alias(libs.plugins.kotlin.android)
    alias(libs.plugins.kotlin.compose)
}

android {
    namespace = "omi.app"
    compileSdk = 36

    defaultConfig {
        applicationId = "house.omi"
        minSdk = 26
        targetSdk = 36
        versionCode = (System.getenv("OMI_VERSION_CODE") ?: "1").toInt()
        versionName = System.getenv("OMI_VERSION_NAME") ?: "0.1.0"
    }

    // Release builds are signed with your own key when OMI_KEYSTORE is set
    // (CI: repository secret OMI_KEYSTORE_B64, docs/android.md). Without it the
    // debug key signs, so it installs, but each CI build has a different debug
    // key and Android then makes you uninstall before updating.
    signingConfigs {
        create("release") {
            val ks = System.getenv("OMI_KEYSTORE")
            if (!ks.isNullOrBlank()) {
                storeFile = file(ks)
                storePassword = System.getenv("OMI_KEYSTORE_PASSWORD")
                keyAlias = System.getenv("OMI_KEY_ALIAS") ?: "omi"
                keyPassword = System.getenv("OMI_KEY_PASSWORD") ?: System.getenv("OMI_KEYSTORE_PASSWORD")
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = false
            signingConfig = if (System.getenv("OMI_KEYSTORE").isNullOrBlank()) signingConfigs.getByName("debug") else signingConfigs.getByName("release")
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    buildFeatures { compose = true }
}

kotlin {
    compilerOptions { jvmTarget.set(org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17) }
}

dependencies {
    implementation(project(":core"))
    implementation(libs.androidx.core.ktx)
    implementation(libs.androidx.activity.compose)
    implementation(libs.androidx.lifecycle.runtime.compose)
    implementation(platform(libs.compose.bom))
    implementation(libs.compose.ui)
    implementation(libs.compose.foundation)
    implementation(libs.compose.material3)
    implementation(libs.kotlinx.coroutines.android)
    testImplementation(libs.junit)
}

tasks.matching { it.name == "testDebugUnitTest" }.configureEach {
    dependsOn(":core:test")
}
