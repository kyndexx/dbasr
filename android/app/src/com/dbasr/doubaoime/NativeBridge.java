package com.dbasr.doubaoime;

/**
 * Frozen Java to Go JNI contract for libdoubaoime.so.
 *
 * <p>All methods are called from Java; events flow back exclusively through
 * {@link #pollEvent(int)} on a dedicated poll thread.</p>
 */
public final class NativeBridge {
    static {
        System.loadLibrary("doubaoime");
    }

    private NativeBridge() {
    }

    public static native boolean init(String filesDir, String configJson);

    public static native String pollEvent(int timeoutMs);

    public static native void configure(String configJson);

    public static native void ensureCredentials();

    public static native void startDictation(long targetToken);

    public static native void stopDictation();

    public static native void cancelDictation();

    public static native long toggleSubtitle();

    public static native void stopSubtitle();

    public static native void feedAudio(int kind, int sampleRate, int channels, int encoding, byte[] data, int offset, int length);

    public static native void deliveryForegroundResult(long requestId, long foregroundToken);

    public static native void deliveryInsertResult(long requestId, boolean inserted, String reason);

    public static native void deliveryCopyResult(long requestId, boolean copied);

    public static native void deliveryToastResult(long requestId, boolean shown);

    public static native void shutdown();
}
