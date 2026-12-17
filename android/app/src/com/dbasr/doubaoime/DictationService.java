package com.dbasr.doubaoime;

import android.Manifest;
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
import android.media.AudioFormat;
import android.media.AudioRecord;
import android.media.MediaRecorder;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.provider.Settings;
import android.widget.Toast;

import com.dbasr.doubaoime.accessibility.DoubaoAccessibilityService;
import com.dbasr.doubaoime.accessibility.TargetRegistry;

import org.json.JSONObject;

/**
 * Foreground service (type microphone) hosting the persistent floating ball.
 * Idle: only the ball overlay is shown and no AudioRecord is running. Tapping
 * the ball starts dictation (mic capture + native engine); the finish capsule
 * or a second ball tap while recording stops it. The notification action
 * "关闭悬浮球" cancels any active dictation, removes overlays, clears the
 * floating_ball_enabled preference, and stops the service.
 */
public class DictationService extends Service implements AppState.OverlayListener {
    public static final String ACTION_START = "com.dbasr.doubaoime.action.START_DICTATION";
    public static final String ACTION_STOP = "com.dbasr.doubaoime.action.STOP_DICTATION";

    private static final String CHANNEL_ID = DoubaoApp.CHANNEL_DICTATION;
    private static final int NOTIFICATION_ID = 1001;

    private Handler mainHandler;
    private OverlayController overlay;
    private NotificationManager notificationManager;

    private boolean foregroundStarted;
    private boolean destroyed;
    private boolean cleanupDone;
    private boolean stopRequested;
    private PcmCapture capture;

    private final OverlayController.OverlayCallbacks ballCallbacks =
            new OverlayController.OverlayCallbacks() {
                @Override
                public void onBallTap() {
                    handleBallTap();
                }

                @Override
                public void onBallDragEnd() {
                    // Position is persisted by OverlayController.
                }

                @Override
                public void onFinishClick() {
                    finishDictation();
                }
            };

    @Override
    public void onCreate() {
        super.onCreate();
        mainHandler = new Handler(Looper.getMainLooper());
        overlay = OverlayController.get(this);
        notificationManager = (NotificationManager) getSystemService(Context.NOTIFICATION_SERVICE);
        AppState.addOverlayListener(this);
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        String action = intent != null ? intent.getAction() : null;
        if (ACTION_STOP.equals(action)) {
            handleStopAction();
            return START_NOT_STICKY;
        }
        if (destroyed) {
            return START_NOT_STICKY;
        }
        if (cleanupDone || !foregroundStarted) {
            // Fresh run on a reused instance whose previous run already tore
            // down (stopSelf not yet delivered): reset per-run state so the
            // ball/overlay listeners and capture work and startForeground runs.
            cleanupDone = false;
            stopRequested = false;
            stopCapture();
            AppState.setDictationActive(false);
            TargetRegistry.clear();
        }
        if (!ensureForeground()) {
            // Includes SecurityException when RECORD_AUDIO / FGS permission is missing.
            Toast.makeText(this, "无法启动悬浮球服务", Toast.LENGTH_SHORT).show();
            AppConfig.prefs(this).edit()
                    .putBoolean(AppConfig.KEY_FLOATING_BALL_ENABLED, false).apply();
            releaseEverything();
            stopSelf();
            return START_NOT_STICKY;
        }
        SharedPreferences prefs = AppConfig.prefs(this);
        if (!prefs.getBoolean(AppConfig.KEY_FLOATING_BALL_ENABLED, false)) {
            // Toggled off while the start request was in flight.
            releaseEverything();
            stopSelf();
            return START_NOT_STICKY;
        }
        if (!hasOverlayPermission() || !hasMicPermission()) {
            Toast.makeText(this,
                    !hasOverlayPermission() ? "请授予悬浮窗权限" : "请授予麦克风权限",
                    Toast.LENGTH_SHORT).show();
            prefs.edit().putBoolean(AppConfig.KEY_FLOATING_BALL_ENABLED, false).apply();
            releaseEverything();
            stopSelf();
            return START_NOT_STICKY;
        }
        if (!overlay.showBall(ballCallbacks)) {
            Toast.makeText(this, "无法显示悬浮球，请检查悬浮窗权限", Toast.LENGTH_SHORT).show();
            prefs.edit().putBoolean(AppConfig.KEY_FLOATING_BALL_ENABLED, false).apply();
            releaseEverything();
            stopSelf();
            return START_NOT_STICKY;
        }
        updateNotification();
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
        AppState.removeOverlayListener(this);
        releaseEverything();
        super.onDestroy();
    }

    private boolean ensureForeground() {
        try {
            Notification notification = buildNotification("悬浮球已开启");
            startForeground(NOTIFICATION_ID, notification,
                    ServiceInfo.FOREGROUND_SERVICE_TYPE_MICROPHONE);
            foregroundStarted = true;
            AppState.setDictationServiceStarting(false);
            AppState.setDictationServiceRunning(true);
            return true;
        } catch (Throwable t) {
            // SecurityException when permission missing; never crash the UI process.
            AppState.setDictationServiceStarting(false);
            AppState.setDictationServiceRunning(false);
            return false;
        }
    }

    private void handleStopAction() {
        stopCapture();
        if (AppState.isDictationActive() || stopRequested) {
            try {
                NativeBridge.cancelDictation();
            } catch (Throwable ignored) {
                // Native bridge unavailable or already stopped.
            }
        }
        overlay.hideDictationAll();
        overlay.setBallActive(false);
        AppState.setDictationActive(false);
        TargetRegistry.clear();
        stopRequested = false;
        AppConfig.prefs(this).edit()
                .putBoolean(AppConfig.KEY_FLOATING_BALL_ENABLED, false).apply();
        releaseEverything();
        AppState.notifyStateChanged();
        stopSelf();
    }

    /** One-way teardown; does not call stopSelf so onDestroy can reuse it safely. */
    private void releaseEverything() {
        if (cleanupDone) {
            return;
        }
        cleanupDone = true;
        stopCapture();
        if (AppState.isDictationActive() || stopRequested) {
            try {
                NativeBridge.cancelDictation();
            } catch (Throwable ignored) {
                // Native bridge unavailable.
            }
        }
        overlay.hideDictationAll();
        overlay.removeBall();
        overlay.setBallActive(false);
        AppState.setDictationActive(false);
        stopRequested = false;
        TargetRegistry.clear();
        if (foregroundStarted) {
            foregroundStarted = false;
            try {
                stopForeground(STOP_FOREGROUND_REMOVE);
            } catch (Throwable ignored) {
                // Already detached.
            }
        }
        AppState.setDictationServiceStarting(false);
        AppState.setDictationServiceRunning(false);
        // Ensure the UI re-reads prefs even if every state flag was already false.
        AppState.notifyStateChanged();
    }

    @Override
    public void onOverlayEvent(String op, JSONObject event) {
        if (destroyed || cleanupDone) {
            return;
        }
        switch (op) {
            case "show": {
                if (!overlay.showDictation(
                        AppConfig.str(event, "status"),
                        AppConfig.str(event, "text"),
                        AppConfig.str(event, "level"))) {
                    handleOverlayUnavailable();
                    return;
                }
                updateNotification();
                break;
            }
            case "update": {
                if (overlay.isDictationVisible()) {
                    overlay.updateDictation(
                            AppConfig.str(event, "status"),
                            AppConfig.str(event, "text"),
                            AppConfig.str(event, "level"));
                }
                break;
            }
            case "status":
                overlay.setDictationStatus(
                        AppConfig.str(event, "status"), AppConfig.str(event, "level"));
                break;
            case "text":
                overlay.setDictationText(AppConfig.str(event, "text"));
                break;
            case "level":
                overlay.setDictationLevel((float) AppConfig.dbl(event, "value", 0d));
                break;
            case "finishable":
                overlay.setDictationFinishable(AppConfig.bool(event, "value", false));
                break;
            case "hide":
                overlay.hideDictationAll();
                updateNotification();
                break;
            case "reset":
                resetSessionState();
                break;
            default:
                // Ignore unknown overlay ops defensively.
                break;
        }
    }

    private void handleOverlayUnavailable() {
        if (destroyed || cleanupDone) {
            return;
        }
        Toast.makeText(this, "悬浮窗权限不可用，悬浮球已关闭", Toast.LENGTH_SHORT).show();
        AppConfig.prefs(this).edit()
                .putBoolean(AppConfig.KEY_FLOATING_BALL_ENABLED, false).apply();
        releaseEverything();
        stopSelf();
    }

    private void handleBallTap() {
        if (destroyed || cleanupDone) {
            return;
        }
        if (AppState.isSubtitleActive() || AppState.isSubtitleServiceRunning()) {
            Toast.makeText(this, "实时字幕进行中，暂时无法听写", Toast.LENGTH_SHORT).show();
            return;
        }
        if (AppState.isDictationActive() || stopRequested) {
            // Preparing/working: ignore. Recording (finishable): stop.
            if (!stopRequested && overlay.isDictationFinishable()) {
                finishDictation();
            }
            return;
        }
        startDictation();
    }

    private void startDictation() {
        if (destroyed || cleanupDone) {
            return;
        }
        if (AppState.isSubtitleActive() || AppState.isSubtitleServiceRunning()) {
            Toast.makeText(this, "实时字幕进行中，暂时无法听写", Toast.LENGTH_SHORT).show();
            return;
        }
        if (AppState.isDictationActive()) {
            return;
        }
        if (!AppState.isReady()) {
            Toast.makeText(this, "正在初始化，请稍候", Toast.LENGTH_SHORT).show();
            return;
        }
        if (!hasMicPermission()) {
            Toast.makeText(this, "缺少麦克风权限", Toast.LENGTH_SHORT).show();
            return;
        }
        if (!hasOverlayPermission()) {
            Toast.makeText(this, "缺少悬浮窗权限", Toast.LENGTH_SHORT).show();
            return;
        }

        long targetToken = DoubaoAccessibilityService.snapshotTargetToken();
        try {
            NativeBridge.startDictation(targetToken);
        } catch (Throwable t) {
            Toast.makeText(this, "无法启动听写", Toast.LENGTH_SHORT).show();
            overlay.hideDictationAll();
            overlay.setBallActive(false);
            AppState.setDictationActive(false);
            TargetRegistry.clear();
            return;
        }
        stopRequested = false;
        AppState.setDictationActive(true);
        overlay.setBallActive(true);
        if (!startMicCapture()) {
            try {
                NativeBridge.cancelDictation();
            } catch (Throwable ignored) {
                // Best-effort cancel.
            }
            overlay.hideDictationAll();
            overlay.setBallActive(false);
            AppState.setDictationActive(false);
            TargetRegistry.clear();
            Toast.makeText(this, "无法使用麦克风", Toast.LENGTH_SHORT).show();
            updateNotification();
            return;
        }
        updateNotification();
    }

    private void finishDictation() {
        if (destroyed || cleanupDone || stopRequested) {
            return;
        }
        if (!AppState.isDictationActive()) {
            overlay.setDictationFinishable(false);
            return;
        }
        stopRequested = true;
        overlay.setDictationFinishable(false);
        stopCapture();
        try {
            NativeBridge.stopDictation();
        } catch (Throwable t) {
            resetSessionState();
            // No engine event will arrive on a bridge failure; clean up locally.
            overlay.hideDictationAll();
            Toast.makeText(this, "结束听写失败", Toast.LENGTH_SHORT).show();
            return;
        }
        updateNotification();
    }

    private void onCaptureError() {
        if (destroyed || cleanupDone) {
            return;
        }
        if (!AppState.isDictationActive()) {
            return;
        }
        Toast.makeText(this, "麦克风异常", Toast.LENGTH_SHORT).show();
        if (stopRequested) {
            return;
        }
        stopRequested = true;
        overlay.setDictationFinishable(false);
        stopCapture();
        try {
            NativeBridge.stopDictation();
        } catch (Throwable t) {
            resetSessionState();
            // No engine event will arrive on a bridge failure; clean up locally.
            overlay.hideDictationAll();
        }
        updateNotification();
    }

    /**
     * Session ended (engine "reset"): stop capture, clear finishable/finish
     * capsule, reset the ball to idle and mark dictation inactive. The
     * dictation panel itself stays visible (with any final status text) until
     * the engine emits overlay "hide".
     */
    private void resetSessionState() {
        stopCapture();
        overlay.resetDictationSession();
        AppState.setDictationActive(false);
        TargetRegistry.clear();
        stopRequested = false;
        updateNotification();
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
                    PcmCapture.KIND_DICTATION, record, rate, 1,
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

        Intent stopIntent = new Intent(this, DictationService.class).setAction(ACTION_STOP);
        PendingIntent stopPending = PendingIntent.getService(
                this, 1, stopIntent,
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
                        "关闭悬浮球", stopPending).build())
                .build();
    }

    private void updateNotification() {
        if (!foregroundStarted || notificationManager == null) {
            return;
        }
        try {
            String text = AppState.isDictationActive() ? "正在听写…" : "点击悬浮球开始听写";
            notificationManager.notify(NOTIFICATION_ID, buildNotification(text));
        } catch (Throwable ignored) {
            // Notification updates are best-effort.
        }
    }
}
