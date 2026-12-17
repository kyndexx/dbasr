package com.dbasr.doubaoime;

import android.content.Context;
import android.view.View;
import android.widget.ScrollView;

/**
 * ScrollView whose own measured height is clamped to a maximum while its
 * child keeps its full measured height. Used to show only the most recent
 * N visual lines of a growing multi-line TextView and auto-scroll to the tail.
 */
final class MaxHeightScrollView extends ScrollView {
    private int maxHeight;

    MaxHeightScrollView(Context context) {
        super(context);
        setVerticalScrollBarEnabled(false);
        setHorizontalScrollBarEnabled(false);
        setOverScrollMode(View.OVER_SCROLL_NEVER);
        setFillViewport(false);
    }

    void setMaxHeight(int maxHeight) {
        if (this.maxHeight != maxHeight) {
            this.maxHeight = maxHeight;
            requestLayout();
        }
    }

    @Override
    protected void onMeasure(int widthMeasureSpec, int heightMeasureSpec) {
        super.onMeasure(widthMeasureSpec, heightMeasureSpec);
        if (maxHeight > 0 && getMeasuredHeight() > maxHeight) {
            // Re-measure with an exact height; ScrollView still measures its
            // child with an UNSPECIFIED height, so the child keeps full height.
            super.onMeasure(widthMeasureSpec,
                    MeasureSpec.makeMeasureSpec(maxHeight, MeasureSpec.EXACTLY));
        }
    }

    void scrollToBottom() {
        View child = getChildCount() > 0 ? getChildAt(0) : null;
        if (child == null) {
            return;
        }
        int viewport = getHeight() - getPaddingTop() - getPaddingBottom();
        int maxScroll = Math.max(0, child.getHeight() - viewport);
        if (getScrollY() != maxScroll) {
            scrollTo(0, maxScroll);
        }
    }

    void postScrollToBottom() {
        post(this::scrollToBottom);
    }
}
