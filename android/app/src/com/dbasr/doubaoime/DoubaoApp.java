package com.dbasr.doubaoime;

import android.app.Application;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Context;
import android.os.Handler;
import android.os.Looper;
import android.widget.Toast;

import com.dbasr.doubaoime.accessibility.DoubaoAccessibilityService;
import com.dbasr.doubaoime.accessibility.TargetRegistry;

import org.json.JSONObject;

import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.atomic.AtomicBoolean;

/**
 * Application entry point: loads cached config, runs native init off the main
 * thread, drains Go events on a dedicated poll thread, and handles JSON events
 * in order on the main thread.
 */
public class DoubaoApp extends Application {
    public static final String CHANNEL_DICTATION = "doubao_dictation";
    public static final String CHANNEL_SUBTITLE = "doubao_subtitle";

    private static final String REASON_WINDOW_CHANGED = "窗口已切换";
    private static final String REASON_PASTE_FAILED = "无法粘贴";

    private Handler mainHandler;
    private final AtomicBoolean running = new AtomicBoolean(true);
    private final AtomicBoolean initInFlight = new AtomicBoolean(false);
    private volatile boolean initDone = false;
    private volatile boolean nativeInitOk = false;
    private ExecutorService configExecutor;

    public static DoubaoApp get(Context context) {
        return (DoubaoApp) context.getApplicationContext();
    }

    @Override
    public void onCreate() {
        super.onCreate();
        mainHandler = new Handler(Looper.getMainLooper());
        configExecutor = Executors.newSingleThreadExecutor(r -> {
            Thread t = new Thread(r, "doubao-config");
            t.setDaemon(true);
            return t;
        });
        ensureNotificationChannels();
        AppState.setInitState(AppState.INIT_REGISTERING, "");
        startPollThread();
        attemptInit();
    }

    private void ensureNotificationChannels() {
        try {
            NotificationManager nm = (NotificationManager) getSystemService(Context.NOTIFICATION_SERVICE);
            if (nm == null) {
                return;
            }
            NotificationChannel dictation = new NotificationChannel(
                    CHANNEL_DICTATION, "悬浮球听写", NotificationManager.IMPORTANCE_LOW);
            dictation.setDescription("悬浮球听写常驻通知");
            dictation.setShowBadge(false);
            nm.createNotificationChannel(dictation);

            NotificationChannel subtitle = new NotificationChannel(
                    CHANNEL_SUBTITLE, "实时字幕", NotificationManager.IMPORTANCE_LOW);
            subtitle.setDescription("实时字幕常驻通知");
            subtitle.setShowBadge(false);
            nm.createNotificationChannel(subtitle);
        } catch (Throwable ignored) {
            // Channels are recreated defensively by services if needed.
        }
    }

    private void startPollThread() {
        Thread t = new Thread(() -> {
            while (running.get()) {
                String raw;
                try {
                    raw = NativeBridge.pollEvent(500);
                } catch (LinkageError e) {
                    postInitError("原生引擎未加载");
                    break;
                } catch (Throwable t2) {
                    if (!initDone) {
                        sleepQuietly(100);
                        continue;
                    }
                    if (nativeInitOk) {
                        postInitError("事件轮询异常");
                    }
                    break;
                }
                if (raw == null || raw.isEmpty()) {
                    continue;
                }
                final JSONObject event;
                try {
                    event = new JSONObject(raw);
                } catch (Throwable ignored) {
                    // Malformed JSON is ignored defensively.
                    continue;
                }
                mainHandler.post(() -> handleEvent(event));
            }
        }, "doubao-event-poll");
        t.setDaemon(true);
        t.start();
    }

    private void sleepQuietly(long ms) {
        try {
            Thread.sleep(ms);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
    }

    private void postInitError(String message) {
        if (mainHandler == null) {
            return;
        }
        mainHandler.post(() -> {
            if (!AppState.isReady() && !AppState.INIT_ERROR.equals(AppState.getInitStatus())) {
                AppState.setInitState(AppState.INIT_ERROR, message);
            }
        });
    }

    private void attemptInit() {
        if (!initInFlight.compareAndSet(false, true)) {
            return;
        }
        Thread t = new Thread(() -> {
            boolean ok = false;
            String error = null;
            try {
                String filesDir = getFilesDir().getAbsolutePath();
                String config = AppConfig.buildConfigJson(DoubaoApp.this);
                ok = NativeBridge.init(filesDir, config);
            } catch (LinkageError e) {
                error = "原生引擎未加载";
            } catch (Throwable t2) {
                error = "原生引擎初始化失败";
            }
            final boolean finalOk = ok;
            final String finalError = error;
            initDone = true;
            nativeInitOk = finalOk;
            initInFlight.set(false);
            if (!finalOk) {
                mainHandler.post(() -> {
                    if (!AppState.isReady() && !AppState.INIT_ERROR.equals(AppState.getInitStatus())) {
                        AppState.setInitState(AppState.INIT_ERROR,
                                finalError != null ? finalError : "初始化失败");
                    }
                });
            }
        }, "doubao-init");
        t.setDaemon(true);
        t.start();
    }

    /**
     * Retry registration via ensureCredentials when init succeeded, otherwise
     * re-attempt native init on a background thread.
     */
    public void retryInit() {
        if (mainHandler == null) {
            return;
        }
        AppState.setInitState(AppState.INIT_REGISTERING, "");
        if (!nativeInitOk) {
            attemptInit();
            return;
        }
        Thread t = new Thread(() -> {
            try {
                NativeBridge.ensureCredentials();
            } catch (LinkageError e) {
                postInitError("原生引擎未加载");
            } catch (Throwable t2) {
                postInitError("重试失败");
            }
        }, "doubao-retry");
        t.setDaemon(true);
        t.start();
    }

    /** Pushes the latest SharedPreferences config to the native bridge. */
    public void applyConfigAsync() {
        if (!nativeInitOk || configExecutor == null) {
            return;
        }
        final String config = AppConfig.buildConfigJson(this);
        try {
            configExecutor.execute(() -> {
                try {
                    NativeBridge.configure(config);
                } catch (Throwable ignored) {
                    // Config will be retried after the next init.
                }
            });
        } catch (Throwable ignored) {
            // Executor shut down during teardown.
        }
    }

    private void handleEvent(JSONObject event) {
        String type = AppConfig.str(event, "type");
        switch (type) {
            case "overlay":
                handleOverlayEvent(event);
                break;
            case "subtitle":
                handleSubtitleEvent(event);
                break;
            case "delivery":
                handleDeliveryEvent(event);
                break;
            case "credentials": {
                String json = AppConfig.str(event, "json");
                if (!json.isEmpty()) {
                    // Stored raw; never logged.
                    AppConfig.setCredentialsJson(this, json);
                }
                break;
            }
            case "init": {
                String status = AppConfig.str(event, "status");
                String message = AppConfig.str(event, "message");
                if (AppState.INIT_REGISTERING.equals(status)
                        || AppState.INIT_READY.equals(status)
                        || AppState.INIT_ERROR.equals(status)) {
                    if (AppState.INIT_READY.equals(status)) {
                        nativeInitOk = true;
                    }
                    AppState.setInitState(status, message);
                }
                break;
            }
            default:
                // Unknown event types are ignored defensively.
                break;
        }
    }

    private void handleOverlayEvent(JSONObject event) {
        String op = AppConfig.str(event, "op");
        if (op.isEmpty()) {
            return;
        }
        if ("show".equals(op)) {
            AppState.setDictationActive(true);
        } else if ("reset".equals(op)) {
            AppState.setDictationActive(false);
            TargetRegistry.clear();
        }
        boolean handled = AppState.dispatchOverlay(op, event);
        if (!handled) {
            if ("reset".equals(op)) {
                // Keep any visible final-status panel; only hide on "hide".
                OverlayController.get(this).resetDictationSession();
            } else if ("hide".equals(op)) {
                OverlayController.get(this).hideDictationAll();
            }
        }
    }

    private void handleSubtitleEvent(JSONObject event) {
        String op = AppConfig.str(event, "op");
        if (op.isEmpty()) {
            return;
        }
        if ("active".equals(op)) {
            long activeRunId = AppState.getSubtitleRunId();
            long eventRunId = AppConfig.num(event, "runId", -1L);
            if (activeRunId > 0L && eventRunId == activeRunId) {
                AppState.setSubtitleActive(AppConfig.bool(event, "value", false));
            }
        }
        AppState.dispatchSubtitle(op, event);
    }

    private void handleDeliveryEvent(JSONObject event) {
        String op = AppConfig.str(event, "op");
        if (op.isEmpty()) {
            return;
        }
        long requestId = AppConfig.num(event, "requestId", 0L);
        switch (op) {
            case "foreground": {
                if (requestId <= 0L) {
                    return;
                }
                long token = TargetRegistry.currentForegroundToken();
                try {
                    NativeBridge.deliveryForegroundResult(requestId, token);
                } catch (Throwable ignored) {
                    // Native bridge unavailable.
                }
                break;
            }
            case "try_insert": {
                if (requestId <= 0L) {
                    return;
                }
                String text = AppConfig.str(event, "text");
                long target = AppConfig.num(event, "target", 0L);
                DoubaoAccessibilityService.InsertResult result =
                        DoubaoAccessibilityService.tryInsert(target, text);
                try {
                    NativeBridge.deliveryInsertResult(requestId, result.inserted, result.reason);
                } catch (Throwable ignored) {
                    // Native bridge unavailable.
                }
                break;
            }
            case "copy": {
                if (requestId <= 0L) {
                    return;
                }
                String text = AppConfig.str(event, "text");
                boolean copied = copyToClipboard(text);
                try {
                    NativeBridge.deliveryCopyResult(requestId, copied);
                } catch (Throwable ignored) {
                    // Native bridge unavailable.
                }
                break;
            }
            case "show_toast": {
                // requestId may be absent/0: still show the Toast, and only
                // report the result when a request id is present.
                String reason = AppConfig.str(event, "reason");
                String message;
                if (REASON_WINDOW_CHANGED.equals(reason)) {
                    message = getString(R.string.toast_window_changed);
                } else if (REASON_PASTE_FAILED.equals(reason)) {
                    message = getString(R.string.toast_paste_failed);
                } else {
                    message = getString(R.string.toast_copied);
                }
                boolean shown;
                try {
                    Toast.makeText(this, message, Toast.LENGTH_LONG).show();
                    shown = true;
                } catch (Throwable t) {
                    shown = false;
                }
                if (requestId > 0L) {
                    try {
                        NativeBridge.deliveryToastResult(requestId, shown);
                    } catch (Throwable ignored) {
                        // Native bridge unavailable.
                    }
                }
                break;
            }
            case "set_last_result": {
                AppState.setLastResult(AppConfig.str(event, "text"));
                break;
            }
            default:
                // Unknown delivery ops are ignored.
                break;
        }
    }

    private boolean copyToClipboard(String text) {
        if (text == null) {
            return false;
        }
        try {
            ClipboardManager cm = (ClipboardManager) getSystemService(Context.CLIPBOARD_SERVICE);
            if (cm == null) {
                return false;
            }
            cm.setPrimaryClip(ClipData.newPlainText(getString(R.string.app_name), text));
            return true;
        } catch (Throwable t) {
            return false;
        }
    }

    @Override
    public void onTerminate() {
        running.set(false);
        try {
            NativeBridge.shutdown();
        } catch (Throwable ignored) {
            // Process is terminating.
        }
        if (configExecutor != null) {
            configExecutor.shutdownNow();
        }
        super.onTerminate();
    }
}
