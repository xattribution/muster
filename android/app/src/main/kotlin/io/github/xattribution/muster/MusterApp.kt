package io.github.xattribution.muster

import android.app.Application
import android.content.Context
import io.github.xattribution.muster.data.KeyWrapper
import io.github.xattribution.muster.data.KeystoreWrapper

open class MusterApp : Application() {
    lateinit var graph: AppGraph
        private set

    override fun onCreate() {
        super.onCreate()
        graph = AppGraph(this, ::keyWrapper)
    }

    /** Where the device key is sealed: the Android Keystore (tests swap it out). */
    open fun keyWrapper(alias: String = "muster-device-key"): KeyWrapper = KeystoreWrapper(alias)
}

val Context.graph: AppGraph get() = (applicationContext as MusterApp).graph
