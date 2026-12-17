package com.dbasr.doubaoime;

import android.content.Context;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.RectF;
import android.view.View;

/** Small five-bar audio level indicator driven by overlay "level" events. */
final class LevelView extends View {
    private static final float[] FACTORS = {0.55f, 0.85f, 1.0f, 0.72f, 0.48f};

    private final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final RectF barRect = new RectF();
    private final float density;
    private float level;

    LevelView(Context context) {
        super(context);
        density = context.getResources().getDisplayMetrics().density;
        paint.setStyle(Paint.Style.FILL);
        paint.setColor(0xFF93C5FD);
    }

    void setLevel(float level) {
        if (Float.isNaN(level) || Float.isInfinite(level)) {
            level = 0f;
        }
        level = Math.max(0f, Math.min(1f, level));
        if (Math.abs(this.level - level) > 0.002f) {
            this.level = level;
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
        int n = FACTORS.length;
        float barW = Math.max(2f * density, w / 11f);
        float gap = barW * 0.9f;
        float total = n * barW + (n - 1) * gap;
        float startX = (w - total) / 2f;
        float minH = Math.max(barW, h * 0.22f);
        float usable = Math.max(0f, h - minH);
        for (int i = 0; i < n; i++) {
            float bh = minH + usable * level * FACTORS[i];
            bh = Math.min(h, Math.max(minH, bh));
            float left = startX + i * (barW + gap);
            float top = (h - bh) / 2f;
            barRect.set(left, top, left + barW, top + bh);
            canvas.drawRoundRect(barRect, barW / 2f, barW / 2f, paint);
        }
    }
}
