package com.dbasr.doubaoime;

import android.content.Context;
import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.Paint;
import android.graphics.RectF;
import android.view.MotionEvent;
import android.view.View;

/**
 * Drawn floating ball: ~60dp dark circle with a microphone glyph. A small
 * movement threshold distinguishes a tap from a drag so the ball can be
 * repositioned without stealing focus.
 */
final class FloatingBallView extends View {
    interface Listener {
        void onTap();

        void onDragStart();

        void onDragMove(float totalDx, float totalDy);

        void onDragEnd();
    }

    private final Paint circlePaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint ringPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint micPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final Paint micStrokePaint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final RectF capsuleRect = new RectF();
    private final RectF cradleRect = new RectF();
    private final float density;
    private final float touchSlop;

    private Listener listener;
    private boolean active;
    private boolean dragging;
    private float downRawX;
    private float downRawY;
    private float lastDx;
    private float lastDy;

    FloatingBallView(Context context) {
        super(context);
        density = context.getResources().getDisplayMetrics().density;
        touchSlop = Math.max(1f, 4f * density);

        circlePaint.setStyle(Paint.Style.FILL);
        circlePaint.setColor(0xE6262930);

        ringPaint.setStyle(Paint.Style.STROKE);
        ringPaint.setStrokeWidth(Math.max(1f, 1f * density));
        ringPaint.setColor(0x40FFFFFF);

        micPaint.setStyle(Paint.Style.FILL);
        micPaint.setColor(Color.WHITE);

        micStrokePaint.setStyle(Paint.Style.STROKE);
        micStrokePaint.setStrokeCap(Paint.Cap.ROUND);
        micStrokePaint.setStrokeJoin(Paint.Join.ROUND);
        micStrokePaint.setStrokeWidth(Math.max(1f, 2f * density));
        micStrokePaint.setColor(Color.WHITE);

        setContentDescription("悬浮球听写");
    }

    void setListener(Listener listener) {
        this.listener = listener;
    }

    void setActive(boolean active) {
        if (this.active != active) {
            this.active = active;
            invalidate();
        }
    }

    @Override
    protected void onDraw(Canvas canvas) {
        super.onDraw(canvas);
        int w = getWidth();
        int h = getHeight();
        if (w <= 0 || h <= 0) {
            return;
        }
        float cx = w / 2f;
        float cy = h / 2f;
        float base = Math.min(w, h);
        float radius = base / 2f - 1.5f * density;

        canvas.drawCircle(cx, cy, radius, circlePaint);

        if (active) {
            ringPaint.setColor(0xFFF87171);
            ringPaint.setStrokeWidth(Math.max(1f, 2.5f * density));
        } else {
            ringPaint.setColor(0x40FFFFFF);
            ringPaint.setStrokeWidth(Math.max(1f, 1f * density));
        }
        canvas.drawCircle(cx, cy, radius - ringPaint.getStrokeWidth() / 2f, ringPaint);

        float cw = base * 0.17f;
        capsuleRect.set(cx - cw, cy - base * 0.31f, cx + cw, cy + base * 0.09f);
        canvas.drawRoundRect(capsuleRect, cw, cw, micPaint);

        cradleRect.set(cx - base * 0.27f, cy - base * 0.17f, cx + base * 0.27f, cy + base * 0.23f);
        canvas.drawArc(cradleRect, 0f, 180f, false, micStrokePaint);

        float stemTop = cy + base * 0.23f;
        float stemBottom = cy + base * 0.33f;
        canvas.drawLine(cx, stemTop, cx, stemBottom, micStrokePaint);
        canvas.drawLine(cx - base * 0.13f, stemBottom, cx + base * 0.13f, stemBottom, micStrokePaint);
    }

    @Override
    public boolean onTouchEvent(MotionEvent event) {
        if (!isEnabled()) {
            return false;
        }
        switch (event.getActionMasked()) {
            case MotionEvent.ACTION_DOWN:
                dragging = false;
                downRawX = event.getRawX();
                downRawY = event.getRawY();
                lastDx = 0f;
                lastDy = 0f;
                return true;
            case MotionEvent.ACTION_MOVE: {
                float dx = event.getRawX() - downRawX;
                float dy = event.getRawY() - downRawY;
                lastDx = dx;
                lastDy = dy;
                if (!dragging && (Math.abs(dx) > touchSlop || Math.abs(dy) > touchSlop)) {
                    dragging = true;
                    Listener l = listener;
                    if (l != null) {
                        l.onDragStart();
                    }
                }
                if (dragging) {
                    Listener l = listener;
                    if (l != null) {
                        l.onDragMove(dx, dy);
                    }
                }
                return true;
            }
            case MotionEvent.ACTION_UP:
                if (dragging) {
                    dragging = false;
                    Listener l = listener;
                    if (l != null) {
                        l.onDragEnd();
                    }
                } else {
                    performClick();
                }
                return true;
            case MotionEvent.ACTION_CANCEL:
                if (dragging) {
                    dragging = false;
                    Listener l = listener;
                    if (l != null) {
                        l.onDragMove(lastDx, lastDy);
                        l.onDragEnd();
                    }
                }
                return true;
            default:
                return super.onTouchEvent(event);
        }
    }

    @Override
    public boolean performClick() {
        super.performClick();
        Listener l = listener;
        if (l != null) {
            l.onTap();
        }
        return true;
    }
}
