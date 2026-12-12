package io.github.xattribution.muster.data

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder
import android.util.Log
import io.github.xattribution.muster.R

/**
 * Keeps the app alive while an update downloads, so it goes on with the app in
 * the background or the screen off. It holds a progress notification and does
 * no work itself: the Updater downloads, and stops it when done.
 */
class UpdateService : Service() {
    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        val n = notification(this, done = 0, size = 0)
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) startForeground(ID, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC)
            else startForeground(ID, n)
        } catch (e: Exception) {
            Log.w(Updater.TAG, "couldn't keep the download running in the background: $e")
            stopSelf()
        }
        return START_NOT_STICKY
    }

    companion object {
        private const val ID = 7301
        private const val CHANNEL = "update"
        @Volatile private var last = 0L

        fun start(context: Context) {
            try {
                context.startForegroundService(Intent(context, UpdateService::class.java))
            } catch (e: Exception) {
                // Android refuses when the app is already in the background; the download still runs
                Log.w(Updater.TAG, "no foreground service: $e")
            }
        }

        fun stop(context: Context) {
            context.stopService(Intent(context, UpdateService::class.java))
        }

        /** Updates the notification, at most once a second. */
        fun progress(context: Context, done: Long, size: Long) {
            val now = System.currentTimeMillis()
            if (now - last < 1_000 && done < size) return
            last = now
            runCatching { context.getSystemService(NotificationManager::class.java).notify(ID, notification(context, done, size)) }
        }

        private fun notification(context: Context, done: Long, size: Long): Notification {
            val nm = context.getSystemService(NotificationManager::class.java)
            if (nm.getNotificationChannel(CHANNEL) == null) {
                nm.createNotificationChannel(NotificationChannel(CHANNEL, "App updates", NotificationManager.IMPORTANCE_LOW))
            }
            val pct = if (size > 0) (done * 100 / size).toInt() else 0
            return Notification.Builder(context, CHANNEL)
                .setSmallIcon(R.drawable.ic_launcher_monochrome)
                .setContentTitle("Downloading the Muster update")
                .setContentText(if (size > 0) "${done / 1_048_576} of ${size / 1_048_576} MB" else "Starting")
                .setProgress(100, pct, size == 0L)
                .setOngoing(true)
                .setOnlyAlertOnce(true)
                .build()
        }
    }
}
