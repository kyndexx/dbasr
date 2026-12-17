package com.dbasr.doubaoime;

import android.content.Context;
import android.content.SharedPreferences;

import org.json.JSONException;
import org.json.JSONObject;

/**
 * SharedPreferences keys and the JSON configuration sent across the JNI
 * bridge. Credentials are stored raw and never logged.
 */
final class AppConfig {
    static final String PREFS_NAME = "doubaoime";

    static final String KEY_CREDENTIALS_JSON = "credentials_json";
    static final String KEY_FLOATING_BALL_ENABLED = "floating_ball_enabled";
    static final String KEY_SUBTITLE_ENABLED = "subtitle_enabled";
    static final String KEY_SUBTITLE_TRANSLATE = "subtitle_translate";
    static final String KEY_SUBTITLE_SOURCE = "subtitle_source";

    static final String KEY_BALL_X = "ball_x";
    static final String KEY_BALL_Y = "ball_y";
    static final String KEY_BALL_HAS_POS = "ball_has_pos";

    static final String SOURCE_SYSTEM = "system";
    static final String SOURCE_MIC = "mic";

    private AppConfig() {
    }

    static SharedPreferences prefs(Context context) {
        return context.getApplicationContext().getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE);
    }

    static String getSubtitleSource(Context context) {
        String source = prefs(context).getString(KEY_SUBTITLE_SOURCE, SOURCE_SYSTEM);
        return SOURCE_MIC.equals(source) ? SOURCE_MIC : SOURCE_SYSTEM;
    }

    static void setSubtitleSource(Context context, String source) {
        String normalized = SOURCE_MIC.equals(source) ? SOURCE_MIC : SOURCE_SYSTEM;
        prefs(context).edit().putString(KEY_SUBTITLE_SOURCE, normalized).apply();
    }

    static void setCredentialsJson(Context context, String json) {
        if (json == null || json.isEmpty()) {
            return;
        }
        prefs(context).edit().putString(KEY_CREDENTIALS_JSON, json).apply();
    }

    /**
     * Builds the bridge config JSON:
     * {"credentials": <object|null>, "subtitle":{"translate_to_chinese":bool},
     *  "subtitle_audio":{"source":"system"|"mic"}}
     */
    static String buildConfigJson(Context context) {
        SharedPreferences p = prefs(context);
        JSONObject root = new JSONObject();
        try {
            root.put("credentials", parseCredentials(p.getString(KEY_CREDENTIALS_JSON, null)));

            JSONObject subtitle = new JSONObject();
            subtitle.put("translate_to_chinese", p.getBoolean(KEY_SUBTITLE_TRANSLATE, false));
            root.put("subtitle", subtitle);

            JSONObject audio = new JSONObject();
            audio.put("source", getSubtitleSource(context));
            root.put("subtitle_audio", audio);
        } catch (JSONException ignored) {
            // Every put above is a primitive or validated object; keep the
            // partial object rather than failing the bridge call.
        }
        return root.toString();
    }

    private static Object parseCredentials(String raw) {
        if (raw == null || raw.trim().isEmpty()) {
            return JSONObject.NULL;
        }
        try {
            return new JSONObject(raw);
        } catch (JSONException e) {
            return JSONObject.NULL;
        }
    }

    // Defensive event field readers: missing fields or unexpected JSON types
    // are ignored instead of throwing or coercing values.

    static String str(JSONObject event, String key) {
        if (event == null || !event.has(key) || event.isNull(key)) {
            return "";
        }
        Object value = event.opt(key);
        return value instanceof String ? (String) value : "";
    }

    static boolean bool(JSONObject event, String key, boolean fallback) {
        if (event == null || !event.has(key) || event.isNull(key)) {
            return fallback;
        }
        Object value = event.opt(key);
        return value instanceof Boolean ? (Boolean) value : fallback;
    }

    static long num(JSONObject event, String key, long fallback) {
        if (event == null || !event.has(key) || event.isNull(key)) {
            return fallback;
        }
        Object value = event.opt(key);
        return value instanceof Number ? ((Number) value).longValue() : fallback;
    }

    static double dbl(JSONObject event, String key, double fallback) {
        if (event == null || !event.has(key) || event.isNull(key)) {
            return fallback;
        }
        Object value = event.opt(key);
        return value instanceof Number ? ((Number) value).doubleValue() : fallback;
    }
}
