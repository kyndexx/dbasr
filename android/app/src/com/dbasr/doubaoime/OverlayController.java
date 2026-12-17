package com.dbasr.doubaoime;

import android.content.Context;
import android.content.SharedPreferences;
import android.graphics.Color;
import android.graphics.Insets;
import android.graphics.PixelFormat;
import android.graphics.Rect;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.provider.Settings;
import android.text.TextUtils;
import android.util.DisplayMetrics;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.view.WindowManager;
import android.view.WindowMetrics;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.TextView;

/**
 * Owns all TYPE_APPLICATION_OVERLAY windows: the floating ball, the dictation
 * panel + its separate touchable finish capsule, and the click-through live
 * subtitle panel. Main-thread only.
 */
final class OverlayController {
    interface OverlayCallbacks {
        void onBallTap();

        void onBallDragEnd();

        void onFinishClick();
    }

    private static final int BALL_SIZE_DP = 60;
    private static final int BALL_MARGIN_DP = 16;
    private static final int PANEL_MARGIN_DP = 16;
    private static final int DICTATION_BOTTOM_MARGIN_DP = 84;
    private static final int SUBTITLE_BOTTOM_MARGIN_DP = 120;
    private static final int DICTATION_MAX_LINES = 3;
    private static final int SUBTITLE_MAX_LINES = 6;
    private static final int MAX_TAIL_CODE_POINTS = 1000;
    private static final float DICTATION_TEXT_SP = 16f;
    private static final float SUBTITLE_TEXT_SP = 18f;
    private static final int DICTATION_LINE_SPACING_DP = 2;
    private static final int SUBTITLE_LINE_SPACING_DP = 4;

    private static volatile OverlayController instance;

    private final Context appContext;
    private final WindowManager wm;

    private int displayW;
    private int displayH;
    private int insetLeft;
    private int insetTop;
    private int insetRight;
    private int insetBottom;

    private OverlayCallbacks callbacks;

    // Floating ball
    private FloatingBallView ballView;
    private WindowManager.LayoutParams ballParams;
    private boolean ballAdded;
    private boolean ballActive;
    private int ballStartX;
    private int ballStartY;

    // Dictation overlay
    private LinearLayout dictationView;
    private TextView dictationStatusView;
    private MaxHeightScrollView dictationScroll;
    private TextView dictationTextView;
    private LevelView dictationLevelView;
    private WindowManager.LayoutParams dictationParams;
    private boolean dictationAdded;
    private boolean finishable;

    // Finish capsule (separate touchable window)
    private TextView finishButton;
    private WindowManager.LayoutParams finishParams;
    private boolean finishAdded;

    // Subtitle overlay
    private LinearLayout subtitleView;
    private TextView subtitleStatusView;
    private MaxHeightScrollView subtitleScroll;
    private TextView subtitleTextView;
    private WindowManager.LayoutParams subtitleParams;
    private boolean subtitleAdded;

    private OverlayController(Context context) {
        appContext = context.getApplicationContext();
        wm = (WindowManager) appContext.getSystemService(Context.WINDOW_SERVICE);
        refreshMetrics();
    }

    static OverlayController get(Context context) {
        OverlayController local = instance;
        if (local == null) {
            synchronized (OverlayController.class) {
                local = instance;
                if (local == null) {
                    local = new OverlayController(context);
                    instance = local;
                }
            }
        }
        return local;
    }

    private int dp(float value) {
        return Math.round(value * appContext.getResources().getDisplayMetrics().density);
    }

    private void refreshMetrics() {
        try {
            WindowMetrics metrics = wm.getCurrentWindowMetrics();
            Rect bounds = metrics.getBounds();
            displayW = Math.max(1, bounds.width());
            displayH = Math.max(1, bounds.height());
            Insets insets = metrics.getWindowInsets().getInsetsIgnoringVisibility(
                    android.view.WindowInsets.Type.systemBars()
                            | android.view.WindowInsets.Type.displayCutout());
            insetLeft = Math.max(0, insets.left);
            insetTop = Math.max(0, insets.top);
            insetRight = Math.max(0, insets.right);
            insetBottom = Math.max(0, insets.bottom);
        } catch (Throwable t) {
            DisplayMetrics dm = appContext.getResources().getDisplayMetrics();
            if (displayW <= 0) {
                displayW = Math.max(1, dm.widthPixels);
            }
            if (displayH <= 0) {
                displayH = Math.max(1, dm.heightPixels);
            }
        }
    }

    private void ensureMetrics() {
        if (displayW <= 0 || displayH <= 0) {
            refreshMetrics();
        }
    }

    private void updateLayoutSafe(View view, WindowManager.LayoutParams params) {
        if (view == null || params == null) {
            return;
        }
        try {
            wm.updateViewLayout(view, params);
        } catch (Throwable ignored) {
            // Window may have been removed (e.g. overlay permission revoked).
        }
    }

    private void removeViewSafe(View view) {
        if (view == null) {
            return;
        }
        try {
            wm.removeView(view);
        } catch (Throwable ignored) {
            // Not attached or already removed.
        }
    }

    private int measureHeight(View view, int width) {
        int wSpec = View.MeasureSpec.makeMeasureSpec(Math.max(1, width), View.MeasureSpec.EXACTLY);
        int hSpec = View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED);
        view.measure(wSpec, hSpec);
        return Math.max(1, view.getMeasuredHeight());
    }

    // ---------------------------------------------------------------------
    // Floating ball
    // ---------------------------------------------------------------------

    boolean showBall(OverlayCallbacks cb) {
        callbacks = cb;
        if (!Settings.canDrawOverlays(appContext)) {
            return false;
        }
        if (ballAdded && ballView != null) {
            ballView.setActive(ballActive);
            return true;
        }
        ensureMetrics();
        try {
            int size = dp(BALL_SIZE_DP);
            FloatingBallView view = new FloatingBallView(appContext);
            view.setActive(ballActive);
            view.setListener(new FloatingBallView.Listener() {
                @Override
                public void onTap() {
                    OverlayCallbacks c = callbacks;
                    if (c != null) {
                        c.onBallTap();
                    }
                }

                @Override
                public void onDragStart() {
                    if (ballAdded && ballParams != null) {
                        ensureMetrics();
                        ballStartX = ballParams.x;
                        ballStartY = ballParams.y;
                    }
                }

                @Override
                public void onDragMove(float totalDx, float totalDy) {
                    if (!ballAdded || ballParams == null || ballView == null) {
                        return;
                    }
                    int newX = clampBallX(Math.round(ballStartX + totalDx));
                    int newY = clampBallY(Math.round(ballStartY + totalDy));
                    if (newX != ballParams.x || newY != ballParams.y) {
                        ballParams.x = newX;
                        ballParams.y = newY;
                        updateLayoutSafe(ballView, ballParams);
                    }
                }

                @Override
                public void onDragEnd() {
                    if (ballAdded && ballParams != null) {
                        AppConfig.prefs(appContext).edit()
                                .putInt(AppConfig.KEY_BALL_X, ballParams.x)
                                .putInt(AppConfig.KEY_BALL_Y, ballParams.y)
                                .putBoolean(AppConfig.KEY_BALL_HAS_POS, true)
                                .apply();
                    }
                    OverlayCallbacks c = callbacks;
                    if (c != null) {
                        c.onBallDragEnd();
                    }
                }
            });

            SharedPreferences prefs = AppConfig.prefs(appContext);
            int x;
            int y;
            if (prefs.getBoolean(AppConfig.KEY_BALL_HAS_POS, false)) {
                x = clampBallX(prefs.getInt(AppConfig.KEY_BALL_X, defaultBallX(size)));
                y = clampBallY(prefs.getInt(AppConfig.KEY_BALL_Y, defaultBallY(size)));
            } else {
                x = clampBallX(defaultBallX(size));
                y = clampBallY(defaultBallY(size));
            }

            WindowManager.LayoutParams lp = new WindowManager.LayoutParams(
                    size, size,
                    WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY,
                    WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE
                            | WindowManager.LayoutParams.FLAG_NOT_TOUCH_MODAL
                            | WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN,
                    PixelFormat.TRANSLUCENT);
            lp.gravity = Gravity.TOP | Gravity.START;
            lp.x = x;
            lp.y = y;
            wm.addView(view, lp);
            ballView = view;
            ballParams = lp;
            ballAdded = true;
            return true;
        } catch (Throwable t) {
            ballView = null;
            ballParams = null;
            ballAdded = false;
            return false;
        }
    }

    private int defaultBallX(int size) {
        return displayW - insetRight - size - dp(BALL_MARGIN_DP);
    }

    private int defaultBallY(int size) {
        return displayH - insetBottom - size - dp(BALL_MARGIN_DP);
    }

    private int clampBallX(int x) {
        int size = dp(BALL_SIZE_DP);
        int min = insetLeft;
        int max = Math.max(min, displayW - insetRight - size);
        return Math.max(min, Math.min(x, max));
    }

    private int clampBallY(int y) {
        int size = dp(BALL_SIZE_DP);
        int min = insetTop;
        int max = Math.max(min, displayH - insetBottom - size);
        return Math.max(min, Math.min(y, max));
    }

    void setBallActive(boolean active) {
        ballActive = active;
        if (ballView != null) {
            ballView.setActive(active);
        }
    }

    boolean isBallVisible() {
        return ballAdded;
    }

    void removeBall() {
        if (ballAdded) {
            removeViewSafe(ballView);
        }
        ballAdded = false;
        ballView = null;
        ballParams = null;
        callbacks = null;
        ballActive = false;
    }

    // ---------------------------------------------------------------------
    // Dictation overlay
    // ---------------------------------------------------------------------

    private int panelX() {
        return insetLeft + dp(PANEL_MARGIN_DP);
    }

    private int panelWidth() {
        int usable = displayW - insetRight - insetLeft - 2 * dp(PANEL_MARGIN_DP);
        return Math.max(dp(120), usable);
    }

    private void ensureDictationView() {
        if (dictationView != null) {
            return;
        }
        LinearLayout root = new LinearLayout(appContext);
        root.setOrientation(LinearLayout.VERTICAL);
        GradientDrawable bg = new GradientDrawable();
        bg.setColor(0xF016181D);
        bg.setCornerRadius(dp(18));
        bg.setStroke(Math.max(1, dp(1)), 0x33FFFFFF);
        root.setBackground(bg);
        int pad = dp(14);
        root.setPadding(pad, pad, pad, pad);
        root.setElevation(dp(8));

        LinearLayout top = new LinearLayout(appContext);
        top.setOrientation(LinearLayout.HORIZONTAL);
        top.setGravity(Gravity.CENTER_VERTICAL);

        dictationStatusView = new TextView(appContext);
        dictationStatusView.setTextSize(TypedValue.COMPLEX_UNIT_SP, 13f);
        dictationStatusView.setSingleLine(true);
        dictationStatusView.setEllipsize(TextUtils.TruncateAt.END);
        dictationStatusView.setTextColor(0xFFE5E7EB);
        top.addView(dictationStatusView,
                new LinearLayout.LayoutParams(0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));

        dictationLevelView = new LevelView(appContext);
        LinearLayout.LayoutParams levelLp =
                new LinearLayout.LayoutParams(dp(70), dp(18));
        levelLp.leftMargin = dp(10);
        top.addView(dictationLevelView, levelLp);

        root.addView(top,
                new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT,
                        ViewGroup.LayoutParams.WRAP_CONTENT));

        dictationTextView = new TextView(appContext);
        dictationTextView.setTextSize(TypedValue.COMPLEX_UNIT_SP, DICTATION_TEXT_SP);
        dictationTextView.setTextColor(Color.WHITE);
        dictationTextView.setIncludeFontPadding(false);
        dictationTextView.setLineSpacing(dp(DICTATION_LINE_SPACING_DP), 1f);
        dictationTextView.setVisibility(View.VISIBLE);

        dictationScroll = new MaxHeightScrollView(appContext);
        dictationScroll.setMaxHeight(maxHeightForLines(dictationTextView, DICTATION_MAX_LINES));
        dictationScroll.setVisibility(View.GONE);
        dictationScroll.addView(dictationTextView,
                new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT,
                        ViewGroup.LayoutParams.WRAP_CONTENT));
        dictationTextView.addOnLayoutChangeListener((v, l, t, r, b, ol, ot, or, ob) -> {
            if (dictationScroll != null) {
                dictationScroll.postScrollToBottom();
            }
        });
        LinearLayout.LayoutParams dictationTextLp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        dictationTextLp.topMargin = dp(6);
        root.addView(dictationScroll, dictationTextLp);

        dictationView = root;
    }

    /** Clamps a string to its last {@code maxCodePoints} Unicode code points. */
    static String trimTail(String text, int maxCodePoints) {
        if (text == null) {
            return "";
        }
        if (maxCodePoints <= 0) {
            return "";
        }
        if (text.length() <= maxCodePoints) {
            return text;
        }
        int index = text.length();
        int count = 0;
        while (index > 0 && count < maxCodePoints) {
            index = text.offsetByCodePoints(index, -1);
            count++;
        }
        return text.substring(index);
    }

    private static int maxHeightForLines(TextView view, int lines) {
        int lineHeight = view.getLineHeight();
        if (lineHeight <= 0) {
            lineHeight = Math.round(view.getTextSize() * 1.4f);
        }
        return Math.max(1, lineHeight) * lines;
    }

    /**
     * Re-resolves SP text sizes and line spacing against the current
     * configuration (font scale / density) and updates both tail viewports.
     */
    private void updateScrollMaxHeights() {
        if (dictationTextView != null) {
            dictationTextView.setTextSize(TypedValue.COMPLEX_UNIT_SP, DICTATION_TEXT_SP);
            dictationTextView.setLineSpacing(dp(DICTATION_LINE_SPACING_DP), 1f);
            if (dictationScroll != null) {
                dictationScroll.setMaxHeight(
                        maxHeightForLines(dictationTextView, DICTATION_MAX_LINES));
            }
        }
        if (subtitleTextView != null) {
            subtitleTextView.setTextSize(TypedValue.COMPLEX_UNIT_SP, SUBTITLE_TEXT_SP);
            subtitleTextView.setLineSpacing(dp(SUBTITLE_LINE_SPACING_DP), 1f);
            if (subtitleScroll != null) {
                subtitleScroll.setMaxHeight(
                        maxHeightForLines(subtitleTextView, SUBTITLE_MAX_LINES));
            }
        }
    }

    private static int toneColor(String level) {
        if (level == null) {
            return 0xFFE5E7EB;
        }
        switch (level) {
            case "recording":
                return 0xFF60A5FA;
            case "preparing":
                return 0xFF9CA3AF;
            case "working":
                return 0xFFFBBF24;
            case "success":
                return 0xFF34D399;
            case "warning":
                return 0xFFFBBF24;
            case "error":
                return 0xFFF87171;
            default:
                return 0xFFE5E7EB;
        }
    }

    private void applyDictationStatus(String status, String level) {
        if (dictationStatusView != null) {
            dictationStatusView.setText(status == null ? "" : status);
            dictationStatusView.setTextColor(toneColor(level));
        }
    }

    private void applyDictationText(String text) {
        String value = text == null ? "" : text;
        boolean empty = value.isEmpty();
        if (dictationTextView != null) {
            dictationTextView.setText(empty ? "" : trimTail(value, MAX_TAIL_CODE_POINTS));
        }
        if (dictationScroll != null) {
            dictationScroll.setVisibility(empty ? View.GONE : View.VISIBLE);
            if (!empty) {
                dictationScroll.postScrollToBottom();
            }
        }
    }

    private void repositionDictationInternal() {
        if (!dictationAdded || dictationView == null || dictationParams == null) {
            return;
        }
        ensureMetrics();
        int width = panelWidth();
        int height = measureHeight(dictationView, width);
        dictationParams.width = width;
        dictationParams.x = panelX();
        dictationParams.y = Math.max(insetTop,
                displayH - insetBottom - dp(DICTATION_BOTTOM_MARGIN_DP) - height);
        updateLayoutSafe(dictationView, dictationParams);
        if (dictationScroll != null) {
            dictationScroll.postScrollToBottom();
        }
        repositionFinishInternal();
    }

    boolean showDictation(String status, String text, String level) {
        if (!Settings.canDrawOverlays(appContext)) {
            return false;
        }
        ensureMetrics();
        ensureDictationView();
        finishable = false;
        hideFinishButtonInternal();
        applyDictationStatus(status, level);
        applyDictationText(text);
        if (dictationLevelView != null) {
            dictationLevelView.setLevel(0f);
        }
        if (dictationParams == null) {
            dictationParams = new WindowManager.LayoutParams();
        }
        dictationParams.type = WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY;
        dictationParams.format = PixelFormat.TRANSLUCENT;
        dictationParams.flags = WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE
                | WindowManager.LayoutParams.FLAG_NOT_TOUCH_MODAL
                | WindowManager.LayoutParams.FLAG_NOT_TOUCHABLE
                | WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN;
        dictationParams.gravity = Gravity.TOP | Gravity.START;
        dictationParams.alpha = 0.8f;
        int width = panelWidth();
        dictationParams.width = width;
        dictationParams.height = ViewGroup.LayoutParams.WRAP_CONTENT;
        if (!dictationAdded) {
            int height = measureHeight(dictationView, width);
            dictationParams.x = panelX();
            dictationParams.y = Math.max(insetTop,
                    displayH - insetBottom - dp(DICTATION_BOTTOM_MARGIN_DP) - height);
            try {
                wm.addView(dictationView, dictationParams);
                dictationAdded = true;
            } catch (Throwable t) {
                dictationAdded = false;
                return false;
            }
        } else {
            repositionDictationInternal();
        }
        if (dictationScroll != null) {
            dictationScroll.postScrollToBottom();
        }
        return true;
    }

    /** Mirrors Windows semantics: updating the overlay clears Finishable. */
    void updateDictation(String status, String text, String level) {
        if (!dictationAdded) {
            return;
        }
        finishable = false;
        hideFinishButtonInternal();
        applyDictationStatus(status, level);
        applyDictationText(text);
        repositionDictationInternal();
    }

    void setDictationStatus(String status, String level) {
        if (!dictationAdded) {
            return;
        }
        applyDictationStatus(status, level);
    }

    void setDictationText(String text) {
        if (!dictationAdded) {
            return;
        }
        applyDictationText(text);
        repositionDictationInternal();
    }

    void setDictationLevel(float value) {
        if (!dictationAdded || dictationLevelView == null) {
            return;
        }
        dictationLevelView.setLevel(value);
    }

    void setDictationFinishable(boolean on) {
        if (!on) {
            finishable = false;
            hideFinishButtonInternal();
            return;
        }
        if (!dictationAdded) {
            finishable = false;
            return;
        }
        finishable = true;
        showFinishButtonInternal();
    }

    boolean isDictationVisible() {
        return dictationAdded;
    }

    boolean isDictationFinishable() {
        return dictationAdded && finishable;
    }

    /** Hides the dictation panel and finish capsule (overlay "hide" op). */
    void hideDictationAll() {
        finishable = false;
        hideFinishButtonInternal();
        if (dictationAdded) {
            removeViewSafe(dictationView);
        }
        dictationAdded = false;
        if (dictationLevelView != null) {
            dictationLevelView.setLevel(0f);
        }
        if (dictationTextView != null) {
            dictationTextView.setText("");
        }
        if (dictationScroll != null) {
            dictationScroll.setVisibility(View.GONE);
            dictationScroll.scrollTo(0, 0);
        }
        if (dictationStatusView != null) {
            dictationStatusView.setText("");
        }
    }

    /**
     * Resets transient dictation session state (finishable, finish capsule,
     * level, ball idle) without hiding the dictation panel. The panel keeps
     * any final status/text visible until an explicit {@link #hideDictationAll()}.
     */
    void resetDictationSession() {
        finishable = false;
        hideFinishButtonInternal();
        if (dictationLevelView != null) {
            dictationLevelView.setLevel(0f);
        }
        setBallActive(false);
    }

    // ---------------------------------------------------------------------
    // Finish capsule
    // ---------------------------------------------------------------------

    private void ensureFinishView() {
        if (finishButton != null) {
            return;
        }
        TextView button = new TextView(appContext);
        button.setText("完成");
        button.setTextSize(TypedValue.COMPLEX_UNIT_SP, 15f);
        button.setTextColor(Color.WHITE);
        button.setTypeface(Typeface.DEFAULT_BOLD);
        button.setGravity(Gravity.CENTER);
        button.setPadding(dp(20), 0, dp(20), 0);
        GradientDrawable bg = new GradientDrawable();
        bg.setColor(0xFF3B82F6);
        bg.setCornerRadius(dp(19));
        button.setBackground(bg);
        button.setElevation(dp(6));
        button.setClickable(true);
        button.setFocusable(false);
        button.setOnClickListener(new View.OnClickListener() {
            @Override
            public void onClick(View v) {
                finishable = false;
                hideFinishButtonInternal();
                OverlayCallbacks c = callbacks;
                if (c != null) {
                    c.onFinishClick();
                }
            }
        });
        finishButton = button;
    }

    private void repositionFinishParamsInternal() {
        if (finishParams == null) {
            return;
        }
        int w = finishParams.width;
        int h = finishParams.height;
        int x = Math.max(insetLeft, displayW - insetRight - dp(PANEL_MARGIN_DP) - w);
        int panelTop = dictationParams != null
                ? dictationParams.y
                : (displayH - insetBottom - dp(DICTATION_BOTTOM_MARGIN_DP));
        int y = Math.max(insetTop, panelTop - h - dp(4));
        finishParams.x = x;
        finishParams.y = y;
    }

    private void repositionFinishInternal() {
        if (!finishAdded || finishButton == null || finishParams == null) {
            return;
        }
        ensureMetrics();
        repositionFinishParamsInternal();
        updateLayoutSafe(finishButton, finishParams);
    }

    private void showFinishButtonInternal() {
        ensureFinishView();
        ensureMetrics();
        int h = dp(38);
        finishButton.measure(
                View.MeasureSpec.makeMeasureSpec(0, View.MeasureSpec.UNSPECIFIED),
                View.MeasureSpec.makeMeasureSpec(h, View.MeasureSpec.EXACTLY));
        int w = Math.max(dp(56), finishButton.getMeasuredWidth());
        if (finishParams == null) {
            finishParams = new WindowManager.LayoutParams();
        }
        finishParams.type = WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY;
        finishParams.format = PixelFormat.TRANSLUCENT;
        finishParams.flags = WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE
                | WindowManager.LayoutParams.FLAG_NOT_TOUCH_MODAL
                | WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN;
        finishParams.gravity = Gravity.TOP | Gravity.START;
        finishParams.width = w;
        finishParams.height = h;
        finishParams.alpha = 1f;
        repositionFinishParamsInternal();
        if (!finishAdded) {
            try {
                wm.addView(finishButton, finishParams);
                finishAdded = true;
            } catch (Throwable t) {
                finishAdded = false;
            }
        } else {
            updateLayoutSafe(finishButton, finishParams);
        }
    }

    private void hideFinishButtonInternal() {
        if (finishAdded) {
            removeViewSafe(finishButton);
        }
        finishAdded = false;
    }

    // ---------------------------------------------------------------------
    // Subtitle overlay
    // ---------------------------------------------------------------------

    private void ensureSubtitleView() {
        if (subtitleView != null) {
            return;
        }
        LinearLayout root = new LinearLayout(appContext);
        root.setOrientation(LinearLayout.VERTICAL);
        GradientDrawable bg = new GradientDrawable();
        bg.setColor(0xF213151A);
        bg.setCornerRadius(dp(16));
        bg.setStroke(Math.max(1, dp(1)), 0x2EFFFFFF);
        root.setBackground(bg);
        int pad = dp(14);
        root.setPadding(pad, pad, pad, pad);
        root.setElevation(dp(8));

        subtitleStatusView = new TextView(appContext);
        subtitleStatusView.setTextSize(TypedValue.COMPLEX_UNIT_SP, 12f);
        subtitleStatusView.setSingleLine(true);
        subtitleStatusView.setEllipsize(TextUtils.TruncateAt.END);
        subtitleStatusView.setTextColor(0xFF93C5FD);
        root.addView(subtitleStatusView,
                new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT,
                        ViewGroup.LayoutParams.WRAP_CONTENT));

        subtitleTextView = new TextView(appContext);
        subtitleTextView.setTextSize(TypedValue.COMPLEX_UNIT_SP, SUBTITLE_TEXT_SP);
        subtitleTextView.setTextColor(Color.WHITE);
        subtitleTextView.setIncludeFontPadding(false);
        subtitleTextView.setLineSpacing(dp(SUBTITLE_LINE_SPACING_DP), 1f);
        subtitleTextView.setVisibility(View.VISIBLE);

        subtitleScroll = new MaxHeightScrollView(appContext);
        subtitleScroll.setMaxHeight(maxHeightForLines(subtitleTextView, SUBTITLE_MAX_LINES));
        subtitleScroll.setVisibility(View.GONE);
        subtitleScroll.addView(subtitleTextView,
                new FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT,
                        ViewGroup.LayoutParams.WRAP_CONTENT));
        subtitleTextView.addOnLayoutChangeListener((v, l, t, r, b, ol, ot, or, ob) -> {
            if (subtitleScroll != null) {
                subtitleScroll.postScrollToBottom();
            }
        });
        LinearLayout.LayoutParams subtitleTextLp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        subtitleTextLp.topMargin = dp(6);
        root.addView(subtitleScroll, subtitleTextLp);

        subtitleView = root;
    }

    private void applySubtitleStatus(String status, String level) {
        if (subtitleStatusView != null) {
            subtitleStatusView.setText(status == null ? "" : status);
            subtitleStatusView.setTextColor(toneColor(level));
        }
    }

    private void applySubtitleText(String text) {
        String value = text == null ? "" : text;
        boolean empty = value.isEmpty();
        if (subtitleTextView != null) {
            subtitleTextView.setText(empty ? "" : trimTail(value, MAX_TAIL_CODE_POINTS));
        }
        if (subtitleScroll != null) {
            subtitleScroll.setVisibility(empty ? View.GONE : View.VISIBLE);
            if (!empty) {
                subtitleScroll.postScrollToBottom();
            }
        }
    }

    private void repositionSubtitleInternal() {
        if (!subtitleAdded || subtitleView == null || subtitleParams == null) {
            return;
        }
        ensureMetrics();
        int width = panelWidth();
        int height = measureHeight(subtitleView, width);
        subtitleParams.width = width;
        subtitleParams.x = panelX();
        subtitleParams.y = Math.max(insetTop,
                displayH - insetBottom - dp(SUBTITLE_BOTTOM_MARGIN_DP) - height);
        updateLayoutSafe(subtitleView, subtitleParams);
        if (subtitleScroll != null) {
            subtitleScroll.postScrollToBottom();
        }
    }

    boolean showSubtitle(String status, String text, String level) {
        if (!Settings.canDrawOverlays(appContext)) {
            return false;
        }
        ensureMetrics();
        ensureSubtitleView();
        applySubtitleStatus(status, level);
        applySubtitleText(text);
        if (subtitleParams == null) {
            subtitleParams = new WindowManager.LayoutParams();
        }
        subtitleParams.type = WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY;
        subtitleParams.format = PixelFormat.TRANSLUCENT;
        subtitleParams.flags = WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE
                | WindowManager.LayoutParams.FLAG_NOT_TOUCH_MODAL
                | WindowManager.LayoutParams.FLAG_NOT_TOUCHABLE
                | WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN;
        subtitleParams.gravity = Gravity.TOP | Gravity.START;
        subtitleParams.alpha = 0.8f;
        int width = panelWidth();
        subtitleParams.width = width;
        subtitleParams.height = ViewGroup.LayoutParams.WRAP_CONTENT;
        if (!subtitleAdded) {
            int height = measureHeight(subtitleView, width);
            subtitleParams.x = panelX();
            subtitleParams.y = Math.max(insetTop,
                    displayH - insetBottom - dp(SUBTITLE_BOTTOM_MARGIN_DP) - height);
            try {
                wm.addView(subtitleView, subtitleParams);
                subtitleAdded = true;
            } catch (Throwable t) {
                subtitleAdded = false;
                return false;
            }
        } else {
            repositionSubtitleInternal();
        }
        if (subtitleScroll != null) {
            subtitleScroll.postScrollToBottom();
        }
        return true;
    }

    void updateSubtitle(String status, String text, String level) {
        if (!subtitleAdded) {
            return;
        }
        applySubtitleStatus(status, level);
        applySubtitleText(text);
        repositionSubtitleInternal();
    }

    void setSubtitleStatus(String status, String level) {
        if (!subtitleAdded) {
            return;
        }
        applySubtitleStatus(status, level);
    }

    void setSubtitleText(String text) {
        if (!subtitleAdded) {
            return;
        }
        applySubtitleText(text);
        repositionSubtitleInternal();
    }

    boolean isSubtitleVisible() {
        return subtitleAdded;
    }

    void hideSubtitleAll() {
        if (subtitleAdded) {
            removeViewSafe(subtitleView);
        }
        subtitleAdded = false;
        if (subtitleTextView != null) {
            subtitleTextView.setText("");
        }
        if (subtitleScroll != null) {
            subtitleScroll.setVisibility(View.GONE);
            subtitleScroll.scrollTo(0, 0);
        }
        if (subtitleStatusView != null) {
            subtitleStatusView.setText("");
        }
    }

    // ---------------------------------------------------------------------
    // Configuration changes (rotation / insets)
    // ---------------------------------------------------------------------

    void onConfigurationChanged() {
        refreshMetrics();
        // Recompute 3-line/6-line viewport clamps for the new font scale/density.
        updateScrollMaxHeights();
        if (ballAdded && ballParams != null && ballView != null) {
            int size = dp(BALL_SIZE_DP);
            boolean custom = AppConfig.prefs(appContext).getBoolean(AppConfig.KEY_BALL_HAS_POS, false);
            if (!custom) {
                ballParams.x = clampBallX(defaultBallX(size));
                ballParams.y = clampBallY(defaultBallY(size));
            } else {
                ballParams.x = clampBallX(ballParams.x);
                ballParams.y = clampBallY(ballParams.y);
            }
            updateLayoutSafe(ballView, ballParams);
        }
        if (dictationAdded) {
            repositionDictationInternal();
        }
        if (subtitleAdded) {
            repositionSubtitleInternal();
        }
    }
}
