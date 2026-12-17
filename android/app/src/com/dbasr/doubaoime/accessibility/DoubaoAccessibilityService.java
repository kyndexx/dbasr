package com.dbasr.doubaoime.accessibility;

import android.accessibilityservice.AccessibilityService;
import android.accessibilityservice.AccessibilityServiceInfo;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.ComponentName;
import android.content.Context;
import android.content.Intent;
import android.os.Bundle;
import android.os.Looper;
import android.provider.Settings;
import android.view.accessibility.AccessibilityEvent;
import android.view.accessibility.AccessibilityManager;
import android.view.accessibility.AccessibilityNodeInfo;

import java.util.List;

/**
 * Optional accessibility service used to insert dictation results into the
 * currently focused editable field. It never acts as an IME and is off unless
 * the user explicitly enables it in system settings.
 *
 * <p>Insertion first places the result on the clipboard (ACTION_PASTE pastes
 * from the clipboard) and performs ACTION_PASTE. A restricted ACTION_SET_TEXT
 * fallback is attempted only when the field is editable and currently empty,
 * to avoid clobbering existing text. Any mismatch or failure is reported back
 * to the native engine, which falls back to clipboard + Toast.</p>
 */
public class DoubaoAccessibilityService extends AccessibilityService {
    private static final String CLIP_LABEL = "豆包语音输入";
    private static final String REASON_WINDOW_CHANGED = "窗口已切换";
    private static final String REASON_PASTE_FAILED = "无法粘贴";

    public static final class InsertResult {
        public final boolean inserted;
        public final String reason;

        private InsertResult(boolean inserted, String reason) {
            this.inserted = inserted;
            this.reason = reason;
        }

        static InsertResult ok() {
            return new InsertResult(true, "");
        }

        static InsertResult fail(String reason) {
            return new InsertResult(false, reason);
        }
    }

    private static volatile DoubaoAccessibilityService instance;

    @Override
    protected void onServiceConnected() {
        super.onServiceConnected();
        instance = this;
    }

    @Override
    public void onAccessibilityEvent(AccessibilityEvent event) {
        // Target snapshots are captured on demand when dictation starts.
    }

    @Override
    public void onInterrupt() {
        // Nothing to interrupt.
    }

    @Override
    public boolean onUnbind(Intent intent) {
        if (instance == this) {
            instance = null;
        }
        TargetRegistry.clear();
        return super.onUnbind(intent);
    }

    @Override
    public void onDestroy() {
        if (instance == this) {
            instance = null;
        }
        TargetRegistry.clear();
        super.onDestroy();
    }

    public static boolean isConnected() {
        return instance != null;
    }

    /**
     * Returns true when the user has enabled this accessibility service in
     * system settings.
     */
    public static boolean isEnabled(Context context) {
        if (context == null) {
            return false;
        }
        Context app = context.getApplicationContext();
        String myPkg = app.getPackageName();
        String myCls = DoubaoAccessibilityService.class.getName();
        try {
            AccessibilityManager am = (AccessibilityManager) app.getSystemService(Context.ACCESSIBILITY_SERVICE);
            if (am != null && am.isEnabled()) {
                List<AccessibilityServiceInfo> list =
                        am.getEnabledAccessibilityServiceList(AccessibilityServiceInfo.FEEDBACK_ALL_MASK);
                if (list != null) {
                    for (AccessibilityServiceInfo info : list) {
                        if (info == null) {
                            continue;
                        }
                        String id = info.getId();
                        ComponentName cn = id == null ? null : ComponentName.unflattenFromString(id);
                        if (cn != null && myPkg.equals(cn.getPackageName())
                                && myCls.equals(cn.getClassName())) {
                            return true;
                        }
                    }
                }
            }
        } catch (Throwable ignored) {
            // Fall through to settings lookup.
        }
        try {
            String enabled = Settings.Secure.getString(
                    app.getContentResolver(), Settings.Secure.ENABLED_ACCESSIBILITY_SERVICES);
            if (enabled != null) {
                for (String entry : enabled.split(":")) {
                    ComponentName cn = ComponentName.unflattenFromString(entry);
                    if (cn != null && myPkg.equals(cn.getPackageName()) && myCls.equals(cn.getClassName())) {
                        return true;
                    }
                }
            }
        } catch (Throwable ignored) {
            // Treat as not enabled.
        }
        return false;
    }

    /**
     * Captures the currently focused editable, non-password field (if any) and
     * returns a fresh non-zero token, or 0 when unavailable. Stale tokens from
     * any previous session are cleared.
     */
    public static long snapshotTargetToken() {
        DoubaoAccessibilityService svc = instance;
        if (svc == null) {
            TargetRegistry.clear();
            return 0L;
        }
        return svc.captureFocusedTarget();
    }

    private long captureFocusedTarget() {
        if (Looper.myLooper() != Looper.getMainLooper()) {
            TargetRegistry.clear();
            return 0L;
        }
        try {
            AccessibilityNodeInfo root = getRootInActiveWindow();
            if (root == null) {
                TargetRegistry.clear();
                return 0L;
            }
            AccessibilityNodeInfo focus = root.findFocus(AccessibilityNodeInfo.FOCUS_INPUT);
            if (focus == null || !focus.isEditable() || focus.isPassword() || !focus.isEnabled()) {
                TargetRegistry.clear();
                return 0L;
            }
            CharSequence pkg = root.getPackageName();
            if (pkg == null) {
                pkg = focus.getPackageName();
            }
            if (pkg == null) {
                TargetRegistry.clear();
                return 0L;
            }
            int windowId = root.getWindowId();
            TargetRegistry.Snapshot snapshot =
                    new TargetRegistry.Snapshot(pkg.toString(), windowId);
            return TargetRegistry.replaceWith(snapshot);
        } catch (Throwable t) {
            TargetRegistry.clear();
            return 0L;
        }
    }

    /**
     * Returns the package/window of the currently active window when the
     * accessibility service is enabled and connected, or null otherwise. Used
     * by TargetRegistry.currentForegroundToken() to resolve delivery
     * "foreground" requests against active target snapshots.
     */
    static TargetRegistry.Snapshot currentForegroundSnapshot() {
        DoubaoAccessibilityService svc = instance;
        if (svc == null || !isEnabled(svc)) {
            return null;
        }
        if (Looper.myLooper() != Looper.getMainLooper()) {
            return null;
        }
        try {
            AccessibilityNodeInfo root = svc.getRootInActiveWindow();
            if (root == null) {
                return null;
            }
            CharSequence pkg = root.getPackageName();
            if (pkg == null) {
                return null;
            }
            return new TargetRegistry.Snapshot(pkg.toString(), root.getWindowId());
        } catch (Throwable t) {
            return null;
        }
    }

    /**
     * Attempts to insert text into the target window captured for {@code token}.
     * Consumes (releases) the token map entry on every path. Must be called on
     * the main thread.
     */
    public static InsertResult tryInsert(long token, String text) {
        TargetRegistry.Snapshot snapshot = TargetRegistry.remove(token);
        DoubaoAccessibilityService svc = instance;
        if (token <= 0L || snapshot == null || svc == null) {
            return InsertResult.fail(REASON_WINDOW_CHANGED);
        }
        if (text == null || text.isEmpty()) {
            return InsertResult.fail(REASON_PASTE_FAILED);
        }
        if (Looper.myLooper() != Looper.getMainLooper()) {
            return InsertResult.fail(REASON_PASTE_FAILED);
        }
        try {
            AccessibilityNodeInfo root = svc.getRootInActiveWindow();
            if (root == null) {
                return InsertResult.fail(REASON_WINDOW_CHANGED);
            }
            if (root.getWindowId() != snapshot.windowId) {
                return InsertResult.fail(REASON_WINDOW_CHANGED);
            }
            CharSequence rootPkg = root.getPackageName();
            if (rootPkg == null || !snapshot.packageName.contentEquals(rootPkg)) {
                return InsertResult.fail(REASON_WINDOW_CHANGED);
            }
            AccessibilityNodeInfo focus = root.findFocus(AccessibilityNodeInfo.FOCUS_INPUT);
            if (focus == null) {
                return InsertResult.fail(REASON_PASTE_FAILED);
            }
            CharSequence focusPkg = focus.getPackageName();
            if (focusPkg != null && !snapshot.packageName.contentEquals(focusPkg)) {
                return InsertResult.fail(REASON_WINDOW_CHANGED);
            }
            int focusWindowId = focus.getWindowId();
            if (focusWindowId >= 0 && focusWindowId != snapshot.windowId) {
                return InsertResult.fail(REASON_WINDOW_CHANGED);
            }
            if (!focus.isEditable() || focus.isPassword() || !focus.isEnabled()) {
                return InsertResult.fail(REASON_PASTE_FAILED);
            }

            // ACTION_PASTE pastes from the clipboard, so place the result there
            // first. The clipboard keeps the result even if insertion succeeds.
            ClipboardManager cm = (ClipboardManager) svc.getSystemService(Context.CLIPBOARD_SERVICE);
            if (cm == null) {
                return InsertResult.fail(REASON_PASTE_FAILED);
            }
            cm.setPrimaryClip(ClipData.newPlainText(CLIP_LABEL, text));

            if (focus.performAction(AccessibilityNodeInfo.ACTION_PASTE)) {
                return InsertResult.ok();
            }

            // Restricted fallback only when the editable field is currently empty.
            CharSequence current = focus.getText();
            boolean empty = current == null || current.length() == 0;
            if (empty) {
                Bundle args = new Bundle();
                args.putCharSequence(
                        AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, text);
                if (focus.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT, args)) {
                    return InsertResult.ok();
                }
            }
            return InsertResult.fail(REASON_PASTE_FAILED);
        } catch (Throwable t) {
            return InsertResult.fail(REASON_PASTE_FAILED);
        }
    }
}
