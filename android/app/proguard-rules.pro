# kotlinx.serialization: keep generated serializers of the shared models
-keepattributes *Annotation*, InnerClasses
-dontnote kotlinx.serialization.**
-keepclassmembers class io.github.xattribution.muster.** {
    *** Companion;
}
-keepclasseswithmembers class io.github.xattribution.muster.** {
    kotlinx.serialization.KSerializer serializer(...);
}
# BouncyCastle: only the lightweight ML-KEM and X25519 classes are used, by name
-keep class org.bouncycastle.crypto.generators.MLKEMKeyPairGenerator { *; }
-keep class org.bouncycastle.crypto.kems.MLKEMExtractor { *; }
-dontwarn org.bouncycastle.**
-dontwarn org.conscrypt.**
-dontwarn org.openjsse.**
-dontwarn javax.naming.**

# tethersys (Reach from anywhere): JNA binds the generated bindings to the Rust
# library by reflection, and calls back into the event listener
-keep class com.sun.jna.** { *; }
-keep class * implements com.sun.jna.** { *; }
-keep class uniffi.tethersys_ffi.** { *; }
-dontwarn java.awt.**
