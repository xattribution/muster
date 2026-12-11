package io.github.xattribution.muster

import io.github.xattribution.muster.data.KeyWrapper

/** The app under Robolectric, which has no Android Keystore. */
class TestApp : MusterApp() {
    override fun keyWrapper(alias: String) = object : KeyWrapper {
        override fun wrap(plain: ByteArray) = plain.reversedArray()
        override fun unwrap(sealed: ByteArray) = sealed.reversedArray()
    }
}
