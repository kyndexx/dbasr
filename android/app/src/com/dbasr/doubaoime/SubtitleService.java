package com.dbasr.doubaoime;

import android.Manifest;
import android.app.Activity;
import android.app.Notification;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.content.pm.ServiceInfo;
import android.content.res.Configuration;
import android.graphics.drawable.Icon;
import android.media.AudioAttributes;
import android.media.AudioFormat;
import android.media.AudioPlaybackCaptureConfiguration;
import android.media.AudioRecord;
import android.media.MediaRecorder;
import android.media.projection.MediaProjection;
import android.media.projection.MediaProjectionManager;
import android.os.Build;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.provider.Settings;
import android.widget.Toast;

import org.json.JSONObject;

/**
 * Foreground service hosting live subtitles. Source is either the microphone
 * (FGS type microphone) or system playback captured through MediaProjection +
 * AudioPlaybackCapture with per-session user consent (FGS type mediaProjection).
 * Consent is never reused; stopping for any reason releases capture/projection,
 * stops the native subtitle engine, hides the overlay and clears
 * subtitle_enabled.
 */
public class SubtitleService extends Service implements AppState.SubtitleListener {
    public static final String ACTION_START = "com.dbasr.doubaoime.action.START_SUBTITLE";
    public static final String ACTION_STOP = "com.dbasr.doubaoime.action.STOP_SUBTITLE";
    public static final String EXTRA_SOURCE = "source";
    public static final String EXTRA_RESULT_CODE = "resultCode";
    public static final String EXTRA_RESULT_DATA = "resultData";

    private static final String CHANNEL_ID = DoubaoApp.CHANNEL_SUBTITLE;
    private static final int NOTIFICATION_ID = 1002;

    private Handler mainHandler;
    private OverlayController overlay;
    private NotificationManager notificationManager;

    private boolean foregroundStarted;
    private boolean destroyed;
    private boolean cleaned;
    private boolean started;
    private boolean engineStarted;
    private long currentRunId;
    private String source = AppConfig.SOURCE_SYSTEM;
    private PcmCapture capture;
    private MediaProjection projection;
    private MediaProjection.Callback projectionCallback;

    @Override
    public void onCreate() {
        super.onCreate();
        mainHandler = new Handler(Looper.getMainLooper());
        overlay = OverlayController.get(this);
        notificationManager = (NotificationManager) getSystemService(Context.NOTIFICATION_SERVICE);
        AppState.addSubtitleListener(this);
    }

    @Override
    @SuppressWarnings("deprecation")
    public int onStartCommand(Intent intent, int flags, int startId) {
        String action = intent != null ? intent.getAction() : null;
        if (ACTION_STOP.equals(action)) {
            cleanup();
            AppState.notifyStateChanged();
            stopSelf();
            return START_NOT_STICKY;
        }
        if (destroyed) {
            return START_NOT_STICKY;
        }
        if (started) {
            // Duplicate start on an already-running instance: re-assert
            // foreground for this start request and keep the active run.
            int activeType = AppConfig.SOURCE_MIC.equals(source)
                    ? ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE
                    : ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION;
            if (!ensureForeground(activeType, "实时字幕运行中（"
                    + (AppConfig.SOURCE_MIC.equals(source) ? "麦克风" : "系统声音") + "）")) {
                Toast.makeText(this, "无法启动实时字幕服务", Toast.LENGTH_SHORT).show();
                cleanup();
                stopSelf();
            }
            return START_NOT_STICKY;
        }
        if (cleaned || !foregroundStarted) {
            // Fresh run on a reused instance whose previous run already cleaned
            // up (stopSelf not yet delivered): reset per-run state; listener
            // registration from onCreate stays intact.
            cleaned = false;
            started = false;
            engineStarted = false;
            foregroundStarted = false;
            currentRunId = 0L;
            AppState.setSubtitleRunId(0L);
            stopCapture();
            projection = null;
            projectionCallback = null;
        }

        String requestedSource = intent != null ? intent.getStringExtra(EXTRA_SOURCE) : null;
        if (requestedSource == null) {
            requestedSource = AppConfig.getSubtitleSource(this);
        }
        source = AppConfig.SOURCE_MIC.equals(requestedSource)
                ? AppConfig.SOURCE_MIC : AppConfig.SOURCE_SYSTEM;
        int resultCode = intent != null
                ? intent.getIntExtra(EXTRA_RESULT_CODE, Activity.RESULT_CANCELED)
                : Activity.RESULT_CANCELED;
        Intent resultData = null;
        if (intent != null) {
            if (Build.VERSION.SDK_INT >= 33) {
                resultData = intent.getParcelableExtra(EXTRA_RESULT_DATA, Intent.class);
            } else {
                resultData = intent.getParcelableExtra(EXTRA_RESULT_DATA);
            }
        }

        int fgsType = AppConfig.SOURCE_MIC.equals(source)
                ? ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE
                : ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION;
        if (!ensureForeground(fgsType, "正在启动实时字幕…")) {
            // Includes SecurityException when FGS permission is missing.
            Toast.makeText(this, "无法启动实时字幕服务", Toast.LENGTH_SHORT).show();
            cleanup();
            stopSelf();
            return START_NOT_STICKY;
        }

        SharedPreferences prefs = AppConfig.prefs(this);
        if (!prefs.getBoolean(AppConfig.KEY_SUBTITLE_ENABLED, false)) {
            // Toggled off while the start request was in flight.
            cleanup();
            stopSelf();
            return START_NOT_STICKY;
        }
        if (AppState.isDictationActive()) {
            Toast.makeText(this, "听写进行中，无法开启实时字幕", Toast.LENGTH_SHORT).show();
            cleanup();
            stopSelf();
            return START_NOT_STICKY;
        }
        if (!AppState.isReady()) {
            Toast.makeText(this, "正在初始化，请稍候", Toast.LENGTH_SHORT).show();
            cleanup();
            stopSelf();
            return START_NOT_STICKY;
        }
        if (!hasMicPermission()) {
            Toast.makeText(this, "缺少麦克风权限", Toast.LENGTH_SHORT).show();
            cleanup();
            stopSelf();
            return START_NOT_STICKY;
        }
        if (!hasOverlayPermission()) {
            Toast.makeText(this, "缺少悬浮窗权限", Toast.LENGTH_SHORT).show();
            cleanup();
            stopSelf();
            return START_NOT_STICKY;
        }

        // Hide any residual dictation panel (e.g. final status waiting for its
        // delayed hide) without stopping DictationService or its ball.
        overlay.hideDictationAll();

        boolean captureOk;
        if (AppConfig.SOURCE_MIC.equals(source)) {
            captureOk = startMicCapture();
        } else {
            captureOk = startSystemCapture(resultCode, resultData);
        }
        if (!captureOk) {
            Toast.makeText(this, "无法开启实时字幕", Toast.LENGTH_SHORT).show();
            cleanup();
            stopSelf();
            return START_NOT_STICKY;
        }

        started = true;
        try {
            // Guarantee the latest prefs-derived config is cached in the bridge
            // before the engine starts a subtitle run and reads it.
            NativeBridge.configure(AppConfig.buildConfigJson(this));
            long runId = NativeBridge.toggleSubtitle();
            if (runId <= 0L) {
                Toast.makeText(this, "无法启动实时字幕", Toast.LENGTH_SHORT).show();
                cleanup();
                stopSelf();
                return START_NOT_STICKY;
            }
            currentRunId = runId;
            engineStarted = true;
            AppState.setSubtitleRunId(runId);
        } catch (Throwable t) {
            Toast.makeText(this, "无法启动实时字幕", Toast.LENGTH_SHORT).show();
            cleanup();
            stopSelf();
            return START_NOT_STICKY;
        }
        updateNotification("实时字幕运行中（"
                + (AppConfig.SOURCE_MIC.equals(source) ? "麦克风" : "系统声音") + "）");
        return START_NOT_STICKY;
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }

    @Override
    public void onConfigurationChanged(Configuration newConfig) {
        super.onConfigurationChanged(newConfig);
        if (overlay != null) {
            overlay.onConfigurationChanged();
        }
    }

    @Override
    public void onDestroy() {
        destroyed = true;
        AppState.removeSubtitleListener(this);
        cleanup();
        super.onDestroy();
    }

    private boolean ensureForeground(int fgsType, String text) {
        try {
            Notification notification = buildNotification(text);
            startForeground(NOTIFICATION_ID, notification, fgsType);
            foregroundStarted = true;
            AppState.setSubtitleServiceStarting(false);
            AppState.setSubtitleServiceRunning(true);
            return true;
        } catch (Throwable t) {
            // SecurityException when permission missing; never crash the UI process.
            AppState.setSubtitleServiceStarting(false);
            AppState.setSubtitleServiceRunning(false);
            return false;
        }
    }

    /** Idempotent teardown; does not call stopSelf so onDestroy can reuse it. */
    private void cleanup() {
        if (cleaned) {
            return;
        }
        cleaned = true;
        started = false;
        currentRunId = 0L;
        AppState.setSubtitleRunId(0L);
        stopCapture();

        MediaProjection mp = projection;
        MediaProjection.Callback callback = projectionCallback;
        projection = null;
        projectionCallback = null;
        if (mp != null) {
            if (callback != null) {
                try {
                    mp.unregisterCallback(callback);
                } catch (Throwable ignored) {
                    // Already unregistered.
                }
            }
            try {
                mp.stop();
            } catch (Throwable ignored) {
                // Already stopped.
            }
        }

        if (engineStarted) {
            engineStarted = false;
            try {
                NativeBridge.stopSubtitle();
            } catch (Throwable ignored) {
                // Native bridge unavailable.
            }
        }

        overlay.hideSubtitleAll();
        AppState.setSubtitleActive(false);
        AppConfig.prefs(this).edit()
                .putBoolean(AppConfig.KEY_SUBTITLE_ENABLED, false).apply();
        AppState.setSubtitleServiceStarting(false);
        AppState.setSubtitleServiceRunning(false);
        if (foregroundStarted) {
            foregroundStarted = false;
            try {
                stopForeground(STOP_FOREGROUND_REMOVE);
            } catch (Throwable ignored) {
                // Already detached.
            }
        }
        // Ensure the UI re-reads prefs even if every state flag was already false.
        AppState.notifyStateChanged();
    }

    @Override
    public void onSubtitleEvent(String op, JSONObject event) {
        if (destroyed || cleaned) {
            return;
        }
        long eventRunId = AppConfig.num(event, "runId", -1L);
        if (currentRunId <= 0L || eventRunId != currentRunId) {
            // Stale event from a previous subtitle run (or missing runId).
            return;
        }
        switch (op) {
            case "show": {
                // Subtitle and dictation panels must never overlap; hide any
                // residual dictation panel (ball/other service stay untouched).
                overlay.hideDictationAll();
                if (!overlay.showSubtitle(
                        AppConfig.str(event, "status"),
                        AppConfig.str(event, "text"),
                        AppConfig.str(event, "level"))) {
                    Toast.makeText(this, "悬浮窗权限不可用，实时字幕已关闭",
                            Toast.LENGTH_SHORT).show();
                    cleanup();
                    stopSelf();
                }
                break;
            }
            case "update":
                if (overlay.isSubtitleVisible()) {
                    overlay.updateSubtitle(
                            AppConfig.str(event, "status"),
                            AppConfig.str(event, "text"),
                            AppConfig.str(event, "level"));
                }
                break;
            case "status":
                overlay.setSubtitleStatus(
                        AppConfig.str(event, "status"), AppConfig.str(event, "level"));
                break;
            case "text":
                overlay.setSubtitleText(AppConfig.str(event, "text"));
                break;
            case "full_text":
                // Accepted for compatibility and ignored for MVP.
                break;
            case "hide":
                overlay.hideSubtitleAll();
                break;
            case "active": {
                // Events are filtered by runId above, so only the current
                // run's active:false can tear the service down.
                boolean active = AppConfig.bool(event, "value", true);
                if (!active && started && engineStarted && !cleaned) {
                    Toast.makeText(this, "实时字幕已停止", Toast.LENGTH_SHORT).show();
                    cleanup();
                    stopSelf();
                }
                break;
            }
            default:
                // Ignore unknown subtitle ops defensively.
                break;
        }
    }

    private boolean startSystemCapture(int resultCode, Intent resultData) {
        if (resultData == null || resultCode != Activity.RESULT_OK) {
            return false;
        }
        MediaProjectionManager mpm =
                (MediaProjectionManager) getSystemService(Context.MEDIA_PROJECTION_SERVICE);
        if (mpm == null) {
            return false;
        }
        final MediaProjection mp;
        try {
            mp = mpm.getMediaProjection(resultCode, resultData);
        } catch (Throwable t) {
            return false;
        }
        if (mp == null) {
            return false;
        }
        projection = mp;
        MediaProjection.Callback callback = new MediaProjection.Callback() {
            @Override
            public void onStop() {
                mainHandler.post(() -> {
                    if (destroyed || cleaned) {
                        return;
                    }
                    Toast.makeText(SubtitleService.this,
                            "屏幕录制已停止，实时字幕已关闭", Toast.LENGTH_SHORT).show();
                    cleanup();
                    stopSelf();
                });
            }
        };
        projectionCallback = callback;
        try {
            mp.registerCallback(callback, mainHandler);
        } catch (Throwable t) {
            projection = null;
            projectionCallback = null;
            try {
                mp.stop();
            } catch (Throwable ignored) {
                // Best-effort cleanup.
            }
            return false;
        }

        int[] rates = new int[]{48000, 44100, 16000};
        for (int rate : rates) {
            AudioRecord record = createPlaybackRecord(mp, rate);
            if (record == null) {
                continue;
            }
            PcmCapture cap = new PcmCapture(
                    PcmCapture.KIND_SUBTITLE, record, rate, 1,
                    () -> mainHandler.post(this::onCaptureError));
            if (cap.start()) {
                capture = cap;
                return true;
            }
        }
        try {
            mp.unregisterCallback(callback);
        } catch (Throwable ignored) {
            // Best-effort cleanup.
        }
        projection = null;
        projectionCallback = null;
        try {
            mp.stop();
        } catch (Throwable ignored) {
            // Best-effort cleanup.
        }
        return false;
    }

    private AudioRecord createPlaybackRecord(MediaProjection mp, int sampleRate) {
        try {
            AudioPlaybackCaptureConfiguration config =
                    new AudioPlaybackCaptureConfiguration.Builder(mp)
                            .addMatchingUsage(AudioAttributes.USAGE_MEDIA)
                            .addMatchingUsage(AudioAttributes.USAGE_GAME)
                            .addMatchingUsage(AudioAttributes.USAGE_UNKNOWN)
                            .build();
            int minBuf = AudioRecord.getMinBufferSize(
                    sampleRate, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT);
            if (minBuf <= 0) {
                minBuf = sampleRate * 2 / 5;
            }
            int bufferSize = Math.max(minBuf, sampleRate / 5 * 2);
            AudioFormat format = new AudioFormat.Builder()
                    .setEncoding(AudioFormat.ENCODING_PCM_16BIT)
                    .setSampleRate(sampleRate)
                    .setChannelMask(AudioFormat.CHANNEL_IN_MONO)
                    .build();
            AudioRecord record = new AudioRecord.Builder()
                    .setAudioFormat(format)
                    .setBufferSizeInBytes(bufferSize)
                    .setAudioPlaybackCaptureConfig(config)
                    .build();
            if (record.getState() != AudioRecord.STATE_INITIALIZED) {
                try {
                    record.release();
                } catch (Throwable ignored) {
                    // Best-effort release.
                }
                return null;
            }
            return record;
        } catch (Throwable t) {
            return null;
        }
    }

    private boolean startMicCapture() {
        stopCapture();
        int[] rates = new int[]{48000, 16000};
        for (int rate : rates) {
            AudioRecord record = createMicRecord(rate);
            if (record == null) {
                continue;
            }
            PcmCapture cap = new PcmCapture(
                    PcmCapture.KIND_SUBTITLE, record, rate, 1,
                    () -> mainHandler.post(this::onCaptureError));
            if (cap.start()) {
                capture = cap;
                return true;
            }
        }
        return false;
    }

    private AudioRecord createMicRecord(int sampleRate) {
        try {
            int minBuf = AudioRecord.getMinBufferSize(
                    sampleRate, AudioFormat.CHANNEL_IN_MONO, AudioFormat.ENCODING_PCM_16BIT);
            if (minBuf <= 0) {
                return null;
            }
            int bufferSize = Math.max(minBuf, sampleRate / 5 * 2);
            AudioRecord record = new AudioRecord(
                    MediaRecorder.AudioSource.MIC,
                    sampleRate,
                    AudioFormat.CHANNEL_IN_MONO,
                    AudioFormat.ENCODING_PCM_16BIT,
                    bufferSize);
            if (record.getState() != AudioRecord.STATE_INITIALIZED) {
                try {
                    record.release();
                } catch (Throwable ignored) {
                    // Best-effort release.
                }
                return null;
            }
            return record;
        } catch (Throwable t) {
            return null;
        }
    }

    private void onCaptureError() {
        if (destroyed || cleaned) {
            return;
        }
        Toast.makeText(this, "音频采集中断，实时字幕已关闭", Toast.LENGTH_SHORT).show();
        cleanup();
        stopSelf();
    }

    private void stopCapture() {
        PcmCapture current = capture;
        capture = null;
        if (current != null) {
            current.stop();
        }
    }

    private boolean hasMicPermission() {
        return checkSelfPermission(Manifest.permission.RECORD_AUDIO)
                == PackageManager.PERMISSION_GRANTED;
    }

    private boolean hasOverlayPermission() {
        return Settings.canDrawOverlays(this);
    }

    private Notification buildNotification(String text) {
        Intent openIntent = new Intent(this, MainActivity.class);
        openIntent.addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_CLEAR_TOP);
        PendingIntent contentIntent = PendingIntent.getActivity(
                this, 0, openIntent,
                PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);

        Intent stopIntent = new Intent(this, SubtitleService.class).setAction(ACTION_STOP);
        PendingIntent stopPending = PendingIntent.getService(
                this, 2, stopIntent,
                PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);

        return new Notification.Builder(this, CHANNEL_ID)
                .setSmallIcon(R.drawable.ic_stat_mic)
                .setContentTitle(getString(R.string.app_name))
                .setContentText(text)
                .setContentIntent(contentIntent)
                .setOngoing(true)
                .setOnlyAlertOnce(true)
                .setShowWhen(false)
                .setCategory(Notification.CATEGORY_SERVICE)
                .addAction(new Notification.Action.Builder(
                        Icon.createWithResource(this, R.drawable.ic_stat_mic),
                        "停止字幕", stopPending).build())
                .build();
    }

    private void updateNotification(String text) {
        if (!foregroundStarted || notificationManager == null) {
            return;
        }
        try {
            notificationManager.notify(NOTIFICATION_ID, buildNotification(text));
        } catch (Throwable ignored) {
            // Notification updates are best-effort.
        }
    }
}
