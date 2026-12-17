package com.dbasr.hellojni;

import android.app.Activity;
import android.os.Bundle;
import android.util.Log;
import android.util.TypedValue;
import android.view.Gravity;
import android.widget.TextView;

public class MainActivity extends Activity {
    private static final String TAG = "DbasrSmoke";

    static {
        System.loadLibrary("gojni");
    }

    public static native String nativeHello();

    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        String result;
        try {
            result = nativeHello();
        } catch (Throwable t) {
            result = "JNI error: " + t;
        }
        Log.i(TAG, result);
        TextView tv = new TextView(this);
        tv.setTextSize(TypedValue.COMPLEX_UNIT_SP, 16);
        tv.setPadding(60, 120, 60, 60);
        tv.setGravity(Gravity.START);
        tv.setText("Dbasr smoke\n\n" + result);
        setContentView(tv);
    }
}
