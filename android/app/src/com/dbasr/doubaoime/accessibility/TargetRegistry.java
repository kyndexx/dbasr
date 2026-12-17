package com.dbasr.doubaoime.accessibility;

import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.atomic.AtomicLong;

/**
 * Maps opaque monotonic target tokens (passed to the native engine and echoed
 * back in overlay/delivery events) to captured input-window snapshots.
 */
public final class TargetRegistry {
    public static final class Snapshot {
        public final String packageName;
        public final int windowId;

        public Snapshot(String packageName, int windowId) {
            this.packageName = packageName == null ? "" : packageName;
            this.windowId = windowId;
        }
    }

    private static final AtomicLong NEXT_TOKEN = new AtomicLong(1L);
    private static final ConcurrentHashMap<Long, Snapshot> SNAPSHOTS = new ConcurrentHashMap<>();

    private TargetRegistry() {
    }

    private static long allocateToken() {
        long token = NEXT_TOKEN.getAndIncrement();
        if (token == 0L) {
            token = NEXT_TOKEN.getAndIncrement();
        }
        return token;
    }

    public static Snapshot get(long token) {
        if (token <= 0L) {
            return null;
        }
        return SNAPSHOTS.get(token);
    }

    public static Snapshot remove(long token) {
        if (token <= 0L) {
            return null;
        }
        return SNAPSHOTS.remove(token);
    }

    public static void clear() {
        SNAPSHOTS.clear();
    }

    /** Drops stale tokens from any previous session and stores the new snapshot. */
    public static long replaceWith(Snapshot snapshot) {
        SNAPSHOTS.clear();
        if (snapshot == null) {
            return 0L;
        }
        long token = allocateToken();
        SNAPSHOTS.put(token, snapshot);
        return token;
    }

    /** Returns the active token matching the given window snapshot, or 0. */
    public static long findToken(String packageName, int windowId) {
        if (packageName == null) {
            return 0L;
        }
        for (Map.Entry<Long, Snapshot> entry : SNAPSHOTS.entrySet()) {
            Snapshot snapshot = entry.getValue();
            if (snapshot != null
                    && snapshot.windowId == windowId
                    && snapshot.packageName.equals(packageName)) {
                return entry.getKey();
            }
        }
        return 0L;
    }

    /**
     * Returns the token of the active snapshot whose window is currently the
     * focused/active window, or 0 when accessibility is unavailable/disabled,
     * no snapshot is active, or the current window no longer matches.
     */
    public static long currentForegroundToken() {
        Snapshot current = DoubaoAccessibilityService.currentForegroundSnapshot();
        if (current == null) {
            return 0L;
        }
        return findToken(current.packageName, current.windowId);
    }
}
