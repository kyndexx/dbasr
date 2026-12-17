package com.dbasr.doubaoime;

import android.os.Handler;
import android.os.Looper;

import org.json.JSONObject;

import java.util.concurrent.CopyOnWriteArrayList;

/**
 * Process-local state and listener registry. All listener callbacks are
 * dispatched on the main thread.
 */
final class AppState {
    static final String INIT_REGISTERING = "registering";
    static final String INIT_READY = "ready";
    static final String INIT_ERROR = "error";

    interface StateListener {
        void onStateChanged();
    }

    interface OverlayListener {
        void onOverlayEvent(String op, JSONObject event);
    }

    interface SubtitleListener {
        void onSubtitleEvent(String op, JSONObject event);
    }

    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    private static final CopyOnWriteArrayList<StateListener> STATE_LISTENERS = new CopyOnWriteArrayList<>();
    private static final CopyOnWriteArrayList<OverlayListener> OVERLAY_LISTENERS = new CopyOnWriteArrayList<>();
    private static final CopyOnWriteArrayList<SubtitleListener> SUBTITLE_LISTENERS = new CopyOnWriteArrayList<>();

    private static volatile String initStatus = INIT_REGISTERING;
    private static volatile String initMessage = "";
    private static volatile boolean dictationActive = false;
    private static volatile boolean subtitleActive = false;
    private static volatile boolean dictationServiceRunning = false;
    private static volatile boolean dictationServiceStarting = false;
    private static volatile boolean subtitleServiceRunning = false;
    private static volatile boolean subtitleServiceStarting = false;
    private static volatile long subtitleRunId = 0L;
    private static volatile String lastResult = "";

    private AppState() {
    }

    static void addStateListener(StateListener listener) {
        if (listener != null) {
            STATE_LISTENERS.addIfAbsent(listener);
        }
    }

    static void removeStateListener(StateListener listener) {
        if (listener != null) {
            STATE_LISTENERS.remove(listener);
        }
    }

    static void addOverlayListener(OverlayListener listener) {
        if (listener != null) {
            OVERLAY_LISTENERS.addIfAbsent(listener);
        }
    }

    static void removeOverlayListener(OverlayListener listener) {
        if (listener != null) {
            OVERLAY_LISTENERS.remove(listener);
        }
    }

    static void addSubtitleListener(SubtitleListener listener) {
        if (listener != null) {
            SUBTITLE_LISTENERS.addIfAbsent(listener);
        }
    }

    static void removeSubtitleListener(SubtitleListener listener) {
        if (listener != null) {
            SUBTITLE_LISTENERS.remove(listener);
        }
    }

    static String getInitStatus() {
        return initStatus;
    }

    static String getInitMessage() {
        return initMessage;
    }

    static boolean isReady() {
        return INIT_READY.equals(initStatus);
    }

    static boolean isDictationActive() {
        return dictationActive;
    }

    static boolean isSubtitleActive() {
        return subtitleActive;
    }

    static boolean isDictationServiceRunning() {
        return dictationServiceRunning;
    }

    static boolean isDictationServiceStarting() {
        return dictationServiceStarting;
    }

    static boolean isSubtitleServiceRunning() {
        return subtitleServiceRunning;
    }

    static boolean isSubtitleServiceStarting() {
        return subtitleServiceStarting;
    }

    /** Active native subtitle run id (>0 while a run owns events), or 0. */
    static long getSubtitleRunId() {
        return subtitleRunId;
    }

    static void setSubtitleRunId(long runId) {
        subtitleRunId = runId;
    }

    static String getLastResult() {
        return lastResult;
    }

    static void setInitState(String status, String message) {
        if (status == null) {
            return;
        }
        initStatus = status;
        initMessage = message == null ? "" : message;
        notifyStateChanged();
    }

    static void setDictationActive(boolean active) {
        if (dictationActive != active) {
            dictationActive = active;
            notifyStateChanged();
        }
    }

    static void setSubtitleActive(boolean active) {
        if (subtitleActive != active) {
            subtitleActive = active;
            notifyStateChanged();
        }
    }

    static void setDictationServiceRunning(boolean running) {
        if (dictationServiceRunning != running) {
            dictationServiceRunning = running;
            notifyStateChanged();
        }
    }

    static void setDictationServiceStarting(boolean starting) {
        if (dictationServiceStarting != starting) {
            dictationServiceStarting = starting;
            notifyStateChanged();
        }
    }

    static void setSubtitleServiceRunning(boolean running) {
        if (subtitleServiceRunning != running) {
            subtitleServiceRunning = running;
            notifyStateChanged();
        }
    }

    static void setSubtitleServiceStarting(boolean starting) {
        if (subtitleServiceStarting != starting) {
            subtitleServiceStarting = starting;
            notifyStateChanged();
        }
    }

    static void setLastResult(String text) {
        lastResult = text == null ? "" : text;
    }

    /**
     * Notifies state listeners on the main thread. Services call this after
     * updating preferences during cleanup/failure so the UI re-reads prefs.
     */
    static void notifyStateChanged() {
        Runnable r = () -> {
            for (StateListener listener : STATE_LISTENERS) {
                try {
                    listener.onStateChanged();
                } catch (Throwable ignored) {
                    // A broken listener must not break state propagation.
                }
            }
        };
        if (Looper.myLooper() == Looper.getMainLooper()) {
            r.run();
        } else {
            MAIN.post(r);
        }
    }

    /** Returns true when at least one overlay listener was notified. */
    static boolean dispatchOverlay(String op, JSONObject event) {
        if (OVERLAY_LISTENERS.isEmpty()) {
            return false;
        }
        Runnable r = () -> {
            for (OverlayListener listener : OVERLAY_LISTENERS) {
                try {
                    listener.onOverlayEvent(op, event);
                } catch (Throwable ignored) {
                    // Keep dispatching to remaining listeners.
                }
            }
        };
        runOnMain(r);
        return true;
    }

    /** Returns true when at least one subtitle listener was notified. */
    static boolean dispatchSubtitle(String op, JSONObject event) {
        if (SUBTITLE_LISTENERS.isEmpty()) {
            return false;
        }
        Runnable r = () -> {
            for (SubtitleListener listener : SUBTITLE_LISTENERS) {
                try {
                    listener.onSubtitleEvent(op, event);
                } catch (Throwable ignored) {
                    // Keep dispatching to remaining listeners.
                }
            }
        };
        runOnMain(r);
        return true;
    }

    private static void runOnMain(Runnable r) {
        if (Looper.myLooper() == Looper.getMainLooper()) {
            r.run();
        } else {
            MAIN.post(r);
        }
    }
}
