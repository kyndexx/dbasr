package com.dbasr.doubaoime;

import android.Manifest;
import android.app.Activity;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.content.res.ColorStateList;
import android.graphics.Color;
import android.graphics.Insets;
import android.graphics.Typeface;
import android.graphics.drawable.ColorDrawable;
import android.graphics.drawable.GradientDrawable;
import android.media.projection.MediaProjectionConfig;
import android.media.projection.MediaProjectionManager;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.provider.Settings;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.view.Window;
import android.view.WindowInsets;
import android.view.WindowInsetsController;
import android.widget.Button;
import android.widget.CompoundButton;
import android.widget.LinearLayout;
import android.widget.RadioButton;
import android.widget.RadioGroup;
import android.widget.ScrollView;
import android.widget.Switch;
import android.widget.TextView;
import android.widget.Toast;

import com.dbasr.doubaoime.accessibility.DoubaoAccessibilityService;

import java.util.ArrayList;
import java.util.List;

/**
 * Settings/launcher screen with permission status rows, floating ball toggle,
 * live subtitle toggle/source/translation controls, and optional accessibility
 * auto-input entry point. Programmatic views only (no AndroidX/Gradle).
 */
public class MainActivity extends Activity {
    private static final int REQ_SCREEN_CAPTURE = 2001;
    private static final int REQ_PERMISSIONS = 2002;

    private static final int COLOR_BG = 0xFF0F1115;
    private static final int COLOR_CARD = 0xFF1A1D24;
    private static final int COLOR_STROKE = 0xFF2A2F3A;
    private static final int COLOR_PRIMARY = 0xFFF5F7FA;
    private static final int COLOR_SECONDARY = 0xFF9AA3B2;
    private static final int COLOR_MUTED = 0xFF8A93A3;
    private static final int COLOR_ACCENT = 0xFF5B9DFF;
    private static final int COLOR_GREEN = 0xFF34D399;
    private static final int COLOR_WARN = 0xFFFBBF24;
    private static final int COLOR_RED = 0xFFF87171;

    private SharedPreferences prefs;
    private Handler mainHandler;
    private boolean updatingUi;
    private boolean awaitingProjectionConsent;
    private boolean resumed;
    private boolean autoStartAttemptInProgress;
    private AppState.StateListener stateListener;

    private TextView initStatusView;
    private Button retryButton;

    private Switch ballSwitch;

    private Switch subtitleSwitch;
    private Switch translateSwitch;
    private RadioGroup sourceGroup;
    private RadioButton sourceMic;
    private RadioButton sourceSystem;
    private int idSourceMic;
    private int idSourceSystem;

    private TextView overlayStatusView;
    private TextView micStatusView;
    private TextView notifStatusView;
    private View notifRow;
    private TextView accessibilityStatusView;

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        prefs = AppConfig.prefs(this);
        mainHandler = new Handler(Looper.getMainLooper());
        configureWindow();
        buildUi();
        applySystemBarAppearance();
        stateListener = new AppState.StateListener() {
            @Override
            public void onStateChanged() {
                if (resumed) {
                    maybeAutoStartDictation();
                }
                refreshUi();
            }
        };
        AppState.addStateListener(stateListener);
        refreshUi();
    }

    @SuppressWarnings("deprecation")
    private void configureWindow() {
        Window window = getWindow();
        window.setBackgroundDrawable(new ColorDrawable(COLOR_BG));
        try {
            window.setStatusBarColor(Color.TRANSPARENT);
            window.setNavigationBarColor(Color.TRANSPARENT);
            window.setNavigationBarContrastEnforced(false);
        } catch (Throwable ignored) {
            // Best effort across API levels.
        }
        if (Build.VERSION.SDK_INT >= 30) {
            window.setDecorFitsSystemWindows(false);
        }
    }

    private void applySystemBarAppearance() {
        if (Build.VERSION.SDK_INT < 30) {
            return;
        }
        try {
            WindowInsetsController controller =
                    getWindow().getDecorView().getWindowInsetsController();
            if (controller != null) {
                controller.setSystemBarsAppearance(
                        0,
                        WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS
                                | WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS);
            }
        } catch (Throwable ignored) {
            // Best effort; dark icons remain readable on the dark background.
        }
    }

    private int dp(float value) {
        return Math.round(value * getResources().getDisplayMetrics().density);
    }

    private TextView makeText(String text, float sp, int color, boolean bold) {
        TextView tv = new TextView(this);
        tv.setText(text);
        tv.setTextSize(TypedValue.COMPLEX_UNIT_SP, sp);
        tv.setTextColor(color);
        if (bold) {
            tv.setTypeface(Typeface.DEFAULT_BOLD);
        }
        return tv;
    }

    private LinearLayout makeCard() {
        LinearLayout card = new LinearLayout(this);
        card.setOrientation(LinearLayout.VERTICAL);
        GradientDrawable bg = new GradientDrawable();
        bg.setColor(COLOR_CARD);
        bg.setCornerRadius(dp(16));
        bg.setStroke(Math.max(1, dp(1)), COLOR_STROKE);
        card.setBackground(bg);
        int pad = dp(16);
        card.setPadding(pad, pad, pad, pad);
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        lp.bottomMargin = dp(14);
        card.setLayoutParams(lp);
        return card;
    }

    private TextView makeSectionTitle(String title) {
        TextView tv = makeText(title, 12f, COLOR_MUTED, true);
        tv.setLetterSpacing(0.08f);
        tv.setPadding(0, 0, 0, dp(4));
        return tv;
    }

    private TextView makeDescription(String text) {
        TextView tv = makeText(text, 12f, COLOR_MUTED, false);
        tv.setLineSpacing(dp(2), 1f);
        tv.setPadding(0, dp(2), 0, 0);
        return tv;
    }

    private Switch makeSwitch(String title) {
        Switch sw = new Switch(this);
        sw.setText(title);
        sw.setTextColor(COLOR_PRIMARY);
        sw.setTextSize(TypedValue.COMPLEX_UNIT_SP, 16f);
        sw.setPadding(0, dp(4), 0, dp(4));
        sw.setMinHeight(dp(48));
        int[][] states = new int[][]{
                new int[]{android.R.attr.state_checked},
                new int[]{-android.R.attr.state_enabled},
                new int[]{}
        };
        ColorStateList thumb = new ColorStateList(states,
                new int[]{COLOR_ACCENT, 0xFF4B5563, 0xFF9AA3B2});
        ColorStateList track = new ColorStateList(states,
                new int[]{0x665B9DFF, 0x334B5563, 0x334B5563});
        sw.setThumbTintList(thumb);
        sw.setTrackTintList(track);
        return sw;
    }

    private RadioButton makeRadio(String text) {
        RadioButton rb = new RadioButton(this);
        rb.setText(text);
        rb.setTextColor(COLOR_PRIMARY);
        rb.setTextSize(TypedValue.COMPLEX_UNIT_SP, 15f);
        rb.setPadding(0, dp(4), 0, dp(4));
        int[][] states = new int[][]{
                new int[]{android.R.attr.state_checked},
                new int[]{-android.R.attr.state_enabled},
                new int[]{}
        };
        rb.setButtonTintList(new ColorStateList(states,
                new int[]{COLOR_ACCENT, 0xFF4B5563, 0xFF9AA3B2}));
        return rb;
    }

    private LinearLayout makePermissionRow(LinearLayout parent, String title,
                                           TextView statusView, View.OnClickListener onClick) {
        LinearLayout row = new LinearLayout(this);
        row.setOrientation(LinearLayout.HORIZONTAL);
        row.setGravity(Gravity.CENTER_VERTICAL);
        row.setMinimumHeight(dp(48));
        row.setPadding(0, dp(2), 0, dp(2));
        row.setClickable(true);
        row.setFocusable(true);
        TypedValue tv = new TypedValue();
        if (getTheme().resolveAttribute(android.R.attr.selectableItemBackground, tv, true)) {
            row.setBackgroundResource(tv.resourceId);
        }

        TextView label = makeText(title, 15f, COLOR_PRIMARY, false);
        row.addView(label, new LinearLayout.LayoutParams(
                0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));

        statusView.setTextSize(TypedValue.COMPLEX_UNIT_SP, 13f);
        statusView.setSingleLine(true);
        row.addView(statusView, new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT));

        TextView arrow = makeText("›", 20f, COLOR_MUTED, false);
        arrow.setPadding(dp(8), 0, 0, 0);
        row.addView(arrow, new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.WRAP_CONTENT, ViewGroup.LayoutParams.WRAP_CONTENT));

        row.setOnClickListener(onClick);
        parent.addView(row, new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));
        return row;
    }

    private void buildUi() {
        ScrollView scroll = new ScrollView(this);
        scroll.setBackgroundColor(COLOR_BG);
        scroll.setFillViewport(true);
        scroll.setClipToPadding(false);
        scroll.setVerticalScrollBarEnabled(false);

        LinearLayout content = new LinearLayout(this);
        content.setOrientation(LinearLayout.VERTICAL);
        content.setPadding(dp(20), dp(16), dp(20), dp(28));
        scroll.addView(content, new ViewGroup.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

        scroll.setOnApplyWindowInsetsListener((v, insets) -> {
            Insets bars = insets.getInsets(
                    WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout());
            v.setPadding(bars.left, bars.top, bars.right, bars.bottom);
            return insets;
        });

        // Header
        TextView title = makeText("豆包语音输入", 26f, COLOR_PRIMARY, true);
        content.addView(title, new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));
        TextView subtitle = makeText("悬浮球听写 · 实时字幕", 13f, COLOR_MUTED, false);
        subtitle.setPadding(0, dp(4), 0, dp(18));
        content.addView(subtitle, new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

        // Init status card
        LinearLayout initCard = makeCard();
        LinearLayout initRow = new LinearLayout(this);
        initRow.setOrientation(LinearLayout.HORIZONTAL);
        initRow.setGravity(Gravity.CENTER_VERTICAL);
        initStatusView = makeText("初始化中…", 15f, COLOR_SECONDARY, false);
        initRow.addView(initStatusView, new LinearLayout.LayoutParams(
                0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));
        retryButton = new Button(this);
        retryButton.setText("重试");
        retryButton.setAllCaps(false);
        retryButton.setTextSize(TypedValue.COMPLEX_UNIT_SP, 14f);
        retryButton.setTextColor(Color.WHITE);
        retryButton.setBackgroundTintList(ColorStateList.valueOf(COLOR_ACCENT));
        retryButton.setMinWidth(dp(72));
        retryButton.setMinHeight(dp(40));
        retryButton.setPadding(dp(16), 0, dp(16), 0);
        retryButton.setOnClickListener(v -> DoubaoApp.get(this).retryInit());
        initRow.addView(retryButton, new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.WRAP_CONTENT, dp(40)));
        initCard.addView(initRow, new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));
        content.addView(initCard);

        // Floating ball card
        LinearLayout ballCard = makeCard();
        ballCard.addView(makeSectionTitle("听写"));
        ballSwitch = makeSwitch("开启悬浮球");
        ballSwitch.setOnCheckedChangeListener((buttonView, isChecked) -> {
            if (updatingUi) {
                return;
            }
            if (isChecked) {
                onUserEnableBall();
            } else {
                onUserDisableBall();
            }
        });
        ballCard.addView(ballSwitch, new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));
        ballCard.addView(makeDescription(
                "开启后显示可拖动悬浮球：点击开始听写，再点悬浮球或「完成」结束。"
                        + "结果优先通过无障碍自动输入，未开启或失败时复制到剪贴板并提示。"),
                new LinearLayout.LayoutParams(
                        ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));
        content.addView(ballCard);

        // Live subtitle card
        LinearLayout subtitleCard = makeCard();
        subtitleCard.addView(makeSectionTitle("实时字幕"));
        subtitleSwitch = makeSwitch("开启实时字幕");
        subtitleSwitch.setOnCheckedChangeListener((buttonView, isChecked) -> {
            if (updatingUi) {
                return;
            }
            if (isChecked) {
                onUserEnableSubtitle();
            } else {
                onUserDisableSubtitle();
            }
        });
        subtitleCard.addView(subtitleSwitch, new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

        TextView sourceLabel = makeText("字幕声音来源", 14f, COLOR_PRIMARY, false);
        sourceLabel.setPadding(0, dp(10), 0, dp(2));
        subtitleCard.addView(sourceLabel, new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

        sourceGroup = new RadioGroup(this);
        sourceGroup.setOrientation(RadioGroup.HORIZONTAL);
        sourceMic = makeRadio("麦克风");
        idSourceMic = View.generateViewId();
        sourceMic.setId(idSourceMic);
        sourceSystem = makeRadio("系统声音");
        idSourceSystem = View.generateViewId();
        sourceSystem.setId(idSourceSystem);
        sourceGroup.addView(sourceMic, new LinearLayout.LayoutParams(
                0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));
        sourceGroup.addView(sourceSystem, new LinearLayout.LayoutParams(
                0, ViewGroup.LayoutParams.WRAP_CONTENT, 1f));
        sourceGroup.setOnCheckedChangeListener((group, checkedId) -> {
            if (updatingUi) {
                return;
            }
            String source = checkedId == idSourceMic
                    ? AppConfig.SOURCE_MIC : AppConfig.SOURCE_SYSTEM;
            AppConfig.setSubtitleSource(this, source);
            DoubaoApp.get(this).applyConfigAsync();
        });
        subtitleCard.addView(sourceGroup, new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

        translateSwitch = makeSwitch("自动翻译为中文");
        translateSwitch.setPadding(0, dp(6), 0, dp(4));
        translateSwitch.setOnCheckedChangeListener((buttonView, isChecked) -> {
            if (updatingUi) {
                return;
            }
            prefs.edit().putBoolean(AppConfig.KEY_SUBTITLE_TRANSLATE, isChecked).apply();
            DoubaoApp.get(this).applyConfigAsync();
        });
        subtitleCard.addView(translateSwitch, new LinearLayout.LayoutParams(
                ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

        subtitleCard.addView(makeDescription(
                "系统声音通过系统屏幕录制授权采集媒体播放声音；麦克风采集环境声音。"
                        + "开启实时字幕期间无法修改来源与翻译设置。"),
                new LinearLayout.LayoutParams(
                        ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));
        content.addView(subtitleCard);

        // Permissions & optional accessibility
        LinearLayout permCard = makeCard();
        permCard.addView(makeSectionTitle("权限与状态"));

        overlayStatusView = new TextView(this);
        makePermissionRow(permCard, "悬浮窗权限", overlayStatusView, v -> onOverlayRowClick());

        micStatusView = new TextView(this);
        makePermissionRow(permCard, "麦克风权限", micStatusView, v -> onMicRowClick());

        notifStatusView = new TextView(this);
        notifRow = makePermissionRow(permCard, "通知权限", notifStatusView,
                v -> onNotificationRowClick());
        if (Build.VERSION.SDK_INT < 33) {
            notifRow.setVisibility(View.GONE);
        }

        accessibilityStatusView = new TextView(this);
        makePermissionRow(permCard, "无障碍自动输入", accessibilityStatusView,
                v -> openAccessibilitySettings());
        permCard.addView(makeDescription(
                "可选功能，默认关闭。开启后听写结果会尝试自动粘贴到当前输入框；"
                        + "未开启、窗口已切换或无法粘贴时，自动复制到剪贴板并提示。"
                        + "点击前往系统无障碍设置开启。"),
                new LinearLayout.LayoutParams(
                        ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));
        content.addView(permCard);

        setContentView(scroll);
        scroll.requestApplyInsets();
    }

    @Override
    protected void onResume() {
        super.onResume();
        resumed = true;
        handleResumeAutoStart();
        refreshUi();
    }

    @Override
    protected void onPause() {
        resumed = false;
        super.onPause();
    }

    /**
     * Auto-starts DictationService when floating_ball_enabled is persisted and
     * init is ready with all permissions granted. The persisted preference is
     * preserved while init is registering/error or permissions are missing so
     * the switch reflects the user's choice and the service starts as soon as
     * init becomes ready (state listener) or the user returns from granting
     * permissions (onResume). It is cleared only on explicit toggle off, after
     * a service stop/failure, or when startForegroundService fails here.
     */
    private boolean maybeAutoStartDictation() {
        if (autoStartAttemptInProgress) {
            return false;
        }
        boolean ballPref = prefs.getBoolean(AppConfig.KEY_FLOATING_BALL_ENABLED, false);
        if (!ballPref) {
            return false;
        }
        if (AppState.isDictationServiceRunning() || AppState.isDictationServiceStarting()) {
            return false;
        }
        if (!AppState.isReady() || !hasAllRequiredPermissions()) {
            return false;
        }
        autoStartAttemptInProgress = true;
        boolean ok;
        try {
            ok = tryStartDictationService();
        } finally {
            autoStartAttemptInProgress = false;
        }
        if (!ok) {
            prefs.edit().putBoolean(AppConfig.KEY_FLOATING_BALL_ENABLED, false).apply();
            return true;
        }
        return false;
    }

    private void handleResumeAutoStart() {
        boolean changed = maybeAutoStartDictation();

        boolean subtitlePref = prefs.getBoolean(AppConfig.KEY_SUBTITLE_ENABLED, false);
        if (subtitlePref && !AppState.isSubtitleServiceRunning()
                && !AppState.isSubtitleServiceStarting()
                && !awaitingProjectionConsent) {
            // System audio consent is per-session and cannot survive service loss.
            prefs.edit().putBoolean(AppConfig.KEY_SUBTITLE_ENABLED, false).apply();
            changed = true;
        }

        if (changed) {
            refreshUi();
        }
    }

    private void refreshUi() {
        if (Looper.myLooper() != Looper.getMainLooper()) {
            mainHandler.post(this::refreshUi);
            return;
        }
        if (ballSwitch == null) {
            return;
        }

        String status = AppState.getInitStatus();
        String message = AppState.getInitMessage();
        if (AppState.INIT_READY.equals(status)) {
            initStatusView.setText("就绪");
            initStatusView.setTextColor(COLOR_GREEN);
            retryButton.setVisibility(View.GONE);
        } else if (AppState.INIT_ERROR.equals(status)) {
            initStatusView.setText("初始化失败：" + (message.isEmpty() ? "未知错误" : message));
            initStatusView.setTextColor(COLOR_RED);
            retryButton.setVisibility(View.VISIBLE);
        } else {
            initStatusView.setText("初始化中…");
            initStatusView.setTextColor(COLOR_SECONDARY);
            retryButton.setVisibility(View.VISIBLE);
        }

        boolean ready = AppState.isReady();
        updatingUi = true;
        try {
            ballSwitch.setEnabled(ready);
            ballSwitch.setAlpha(ready ? 1f : 0.5f);
            ballSwitch.setChecked(prefs.getBoolean(AppConfig.KEY_FLOATING_BALL_ENABLED, false));

            subtitleSwitch.setEnabled(ready);
            subtitleSwitch.setAlpha(ready ? 1f : 0.5f);
            boolean subtitlePref = prefs.getBoolean(AppConfig.KEY_SUBTITLE_ENABLED, false);
            subtitleSwitch.setChecked(subtitlePref);

            boolean subtitleActive = AppState.isSubtitleActive()
                    || AppState.isSubtitleServiceRunning()
                    || AppState.isSubtitleServiceStarting()
                    || subtitlePref;
            float controlAlpha = subtitleActive ? 0.5f : 1f;
            sourceMic.setEnabled(!subtitleActive);
            sourceSystem.setEnabled(!subtitleActive);
            sourceMic.setAlpha(controlAlpha);
            sourceSystem.setAlpha(controlAlpha);
            translateSwitch.setEnabled(!subtitleActive);
            translateSwitch.setAlpha(controlAlpha);

            String source = AppConfig.getSubtitleSource(this);
            sourceGroup.check(AppConfig.SOURCE_MIC.equals(source) ? idSourceMic : idSourceSystem);
            translateSwitch.setChecked(prefs.getBoolean(AppConfig.KEY_SUBTITLE_TRANSLATE, false));
        } finally {
            updatingUi = false;
        }

        boolean overlayOk = hasOverlayPermission();
        setRowStatus(overlayStatusView, overlayOk, "已授予", "未授予");
        boolean micOk = hasMicPermission();
        setRowStatus(micStatusView, micOk, "已授予", "未授予");
        if (notifRow != null) {
            if (Build.VERSION.SDK_INT < 33) {
                notifRow.setVisibility(View.GONE);
            } else {
                notifRow.setVisibility(View.VISIBLE);
                setRowStatus(notifStatusView, hasNotificationPermission(), "已授予", "未授予");
            }
        }
        boolean a11yOk = DoubaoAccessibilityService.isEnabled(this);
        accessibilityStatusView.setText(a11yOk ? "已开启" : "未开启");
        accessibilityStatusView.setTextColor(a11yOk ? COLOR_GREEN : COLOR_MUTED);
    }

    private void setRowStatus(TextView view, boolean ok, String okText, String badText) {
        if (view == null) {
            return;
        }
        view.setText(ok ? okText : badText);
        view.setTextColor(ok ? COLOR_GREEN : COLOR_WARN);
    }

    private void setCheckedSilently(CompoundButton button, boolean checked) {
        boolean old = updatingUi;
        updatingUi = true;
        try {
            button.setChecked(checked);
        } finally {
            updatingUi = old;
        }
    }

    // ---------------------------------------------------------------------
    // User actions: floating ball
    // ---------------------------------------------------------------------

    private void onUserEnableBall() {
        if (!AppState.isReady()) {
            setCheckedSilently(ballSwitch, false);
            toast("正在初始化，请稍候");
            return;
        }
        if (!hasAllRequiredPermissions()) {
            setCheckedSilently(ballSwitch, false);
            prefs.edit().putBoolean(AppConfig.KEY_FLOATING_BALL_ENABLED, false).apply();
            promptMissingPermissions();
            refreshUi();
            return;
        }
        prefs.edit().putBoolean(AppConfig.KEY_FLOATING_BALL_ENABLED, true).apply();
        autoStartAttemptInProgress = true;
        boolean ok;
        try {
            ok = tryStartDictationService();
        } finally {
            autoStartAttemptInProgress = false;
        }
        if (!ok) {
            prefs.edit().putBoolean(AppConfig.KEY_FLOATING_BALL_ENABLED, false).apply();
            setCheckedSilently(ballSwitch, false);
        }
        refreshUi();
    }

    private void onUserDisableBall() {
        prefs.edit().putBoolean(AppConfig.KEY_FLOATING_BALL_ENABLED, false).apply();
        AppState.setDictationServiceStarting(false);
        try {
            stopService(new Intent(this, DictationService.class));
        } catch (Throwable ignored) {
            // Service already stopped.
        }
        refreshUi();
    }

    private boolean tryStartDictationService() {
        try {
            AppState.setDictationServiceStarting(true);
            Intent intent = new Intent(this, DictationService.class)
                    .setAction(DictationService.ACTION_START);
            startForegroundService(intent);
            return true;
        } catch (Throwable t) {
            AppState.setDictationServiceStarting(false);
            toast("无法启动悬浮球服务");
            return false;
        }
    }

    // ---------------------------------------------------------------------
    // User actions: live subtitles
    // ---------------------------------------------------------------------

    private void onUserEnableSubtitle() {
        if (AppState.isDictationActive()) {
            revertSubtitleSwitch();
            toast("听写进行中，无法开启实时字幕");
            return;
        }
        if (!AppState.isReady()) {
            revertSubtitleSwitch();
            toast("正在初始化，请稍候");
            return;
        }
        if (!hasAllRequiredPermissions()) {
            revertSubtitleSwitch();
            promptMissingPermissions();
            return;
        }
        String source = AppConfig.getSubtitleSource(this);
        prefs.edit().putBoolean(AppConfig.KEY_SUBTITLE_ENABLED, true).apply();
        if (AppConfig.SOURCE_SYSTEM.equals(source)) {
            if (!launchProjectionConsent()) {
                revertSubtitleSwitch();
            }
        } else {
            if (!tryStartSubtitleService(AppConfig.SOURCE_MIC, Activity.RESULT_CANCELED, null)) {
                revertSubtitleSwitch();
            }
        }
        refreshUi();
    }

    private void onUserDisableSubtitle() {
        prefs.edit().putBoolean(AppConfig.KEY_SUBTITLE_ENABLED, false).apply();
        AppState.setSubtitleServiceStarting(false);
        try {
            stopService(new Intent(this, SubtitleService.class));
        } catch (Throwable ignored) {
            // Service already stopped.
        }
        refreshUi();
    }

    private void revertSubtitleSwitch() {
        prefs.edit().putBoolean(AppConfig.KEY_SUBTITLE_ENABLED, false).apply();
        AppState.setSubtitleServiceStarting(false);
        setCheckedSilently(subtitleSwitch, false);
    }

    private boolean launchProjectionConsent() {
        try {
            MediaProjectionManager mpm =
                    (MediaProjectionManager) getSystemService(Context.MEDIA_PROJECTION_SERVICE);
            if (mpm == null) {
                toast("无法获取屏幕录制服务");
                return false;
            }
            Intent captureIntent;
            if (Build.VERSION.SDK_INT >= 34) {
                captureIntent = mpm.createScreenCaptureIntent(
                        MediaProjectionConfig.createConfigForDefaultDisplay());
            } else {
                captureIntent = mpm.createScreenCaptureIntent();
            }
            awaitingProjectionConsent = true;
            startActivityForResult(captureIntent, REQ_SCREEN_CAPTURE);
            return true;
        } catch (Throwable t) {
            awaitingProjectionConsent = false;
            toast("无法打开屏幕录制授权");
            return false;
        }
    }

    private boolean tryStartSubtitleService(String source, int resultCode, Intent data) {
        try {
            AppState.setSubtitleServiceStarting(true);
            Intent intent = new Intent(this, SubtitleService.class)
                    .setAction(SubtitleService.ACTION_START)
                    .putExtra(SubtitleService.EXTRA_SOURCE, source)
                    .putExtra(SubtitleService.EXTRA_RESULT_CODE, resultCode);
            if (data != null) {
                intent.putExtra(SubtitleService.EXTRA_RESULT_DATA, data);
            }
            startForegroundService(intent);
            return true;
        } catch (Throwable t) {
            AppState.setSubtitleServiceStarting(false);
            toast("无法启动实时字幕服务");
            return false;
        }
    }

    @Override
    protected void onActivityResult(int requestCode, int resultCode, Intent data) {
        super.onActivityResult(requestCode, resultCode, data);
        if (requestCode != REQ_SCREEN_CAPTURE) {
            return;
        }
        awaitingProjectionConsent = false;
        boolean stillWanted = prefs.getBoolean(AppConfig.KEY_SUBTITLE_ENABLED, false)
                && !AppState.isDictationActive();
        if (resultCode == RESULT_OK && data != null && stillWanted) {
            if (!tryStartSubtitleService(AppConfig.SOURCE_SYSTEM, resultCode, data)) {
                revertSubtitleSwitch();
            }
        } else {
            revertSubtitleSwitch();
            if (resultCode != RESULT_OK) {
                toast("未授予屏幕录制权限，实时字幕未开启");
            } else if (data == null) {
                toast("屏幕录制授权无效，实时字幕未开启");
            }
        }
        refreshUi();
    }

    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        refreshUi();
    }

    // ---------------------------------------------------------------------
    // Permissions
    // ---------------------------------------------------------------------

    private boolean hasOverlayPermission() {
        return Settings.canDrawOverlays(this);
    }

    private boolean hasMicPermission() {
        return checkSelfPermission(Manifest.permission.RECORD_AUDIO)
                == PackageManager.PERMISSION_GRANTED;
    }

    private boolean hasNotificationPermission() {
        if (Build.VERSION.SDK_INT < 33) {
            return true;
        }
        return checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS)
                == PackageManager.PERMISSION_GRANTED;
    }

    private boolean hasAllRequiredPermissions() {
        return hasOverlayPermission() && hasMicPermission() && hasNotificationPermission();
    }

    private void promptMissingPermissions() {
        boolean overlay = hasOverlayPermission();
        boolean mic = hasMicPermission();
        boolean notif = hasNotificationPermission();
        List<String> names = new ArrayList<>();
        List<String> runtime = new ArrayList<>();
        if (!overlay) {
            names.add("悬浮窗");
        }
        if (!mic) {
            names.add("麦克风");
            runtime.add(Manifest.permission.RECORD_AUDIO);
        }
        if (!notif) {
            names.add("通知");
            if (Build.VERSION.SDK_INT >= 33) {
                runtime.add(Manifest.permission.POST_NOTIFICATIONS);
            }
        }
        if (names.isEmpty()) {
            return;
        }
        StringBuilder sb = new StringBuilder("请先授予");
        for (int i = 0; i < names.size(); i++) {
            if (i > 0) {
                sb.append("、");
            }
            sb.append(names.get(i));
        }
        sb.append("权限");
        toast(sb.toString());
        if (!overlay) {
            openOverlaySettings();
            return;
        }
        if (!runtime.isEmpty()) {
            try {
                requestPermissions(runtime.toArray(new String[0]), REQ_PERMISSIONS);
            } catch (Throwable t) {
                toast("无法申请权限");
            }
        }
    }

    private void onOverlayRowClick() {
        if (hasOverlayPermission()) {
            toast("悬浮窗权限已授予");
            return;
        }
        openOverlaySettings();
    }

    private void openOverlaySettings() {
        try {
            startActivity(new Intent(Settings.ACTION_MANAGE_OVERLAY_PERMISSION,
                    Uri.parse("package:" + getPackageName())));
        } catch (Throwable t) {
            try {
                startActivity(new Intent(Settings.ACTION_MANAGE_OVERLAY_PERMISSION));
            } catch (Throwable t2) {
                toast("无法打开悬浮窗权限设置");
            }
        }
    }

    private void onMicRowClick() {
        if (hasMicPermission()) {
            toast("麦克风权限已授予");
            return;
        }
        try {
            requestPermissions(new String[]{Manifest.permission.RECORD_AUDIO}, REQ_PERMISSIONS);
        } catch (Throwable t) {
            toast("无法申请麦克风权限");
        }
    }

    private void onNotificationRowClick() {
        if (Build.VERSION.SDK_INT < 33) {
            return;
        }
        if (hasNotificationPermission()) {
            openNotificationSettings();
            return;
        }
        try {
            requestPermissions(new String[]{Manifest.permission.POST_NOTIFICATIONS}, REQ_PERMISSIONS);
        } catch (Throwable t) {
            toast("无法申请通知权限");
        }
    }

    private void openNotificationSettings() {
        try {
            Intent intent = new Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS);
            intent.putExtra(Settings.EXTRA_APP_PACKAGE, getPackageName());
            startActivity(intent);
        } catch (Throwable t) {
            toast("无法打开通知设置");
        }
    }

    private void openAccessibilitySettings() {
        try {
            startActivity(new Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS));
        } catch (Throwable t) {
            toast("无法打开无障碍设置");
        }
    }

    @Override
    public void onRequestPermissionsResult(int requestCode, String[] permissions, int[] grantResults) {
        super.onRequestPermissionsResult(requestCode, permissions, grantResults);
        if (resumed) {
            maybeAutoStartDictation();
        }
        refreshUi();
    }

    private void toast(String message) {
        try {
            Toast.makeText(this, message, Toast.LENGTH_SHORT).show();
        } catch (Throwable ignored) {
            // Never let a toast failure crash the UI.
        }
    }

    @Override
    protected void onDestroy() {
        if (stateListener != null) {
            AppState.removeStateListener(stateListener);
        }
        if (mainHandler != null) {
            mainHandler.removeCallbacksAndMessages(null);
        }
        super.onDestroy();
    }
}
