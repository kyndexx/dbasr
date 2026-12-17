package com.dbasr.doubaoime;

import android.media.AudioRecord;

import java.util.concurrent.atomic.AtomicBoolean;

/**
 * Reads PCM16 mono chunks from an initialized AudioRecord on a dedicated
 * capture thread and forwards them to NativeBridge.feedAudio. The record is
 * released on the capture thread when the loop exits.
 */
final class PcmCapture {
    interface ErrorCallback {
        void onError();
    }

    static final int KIND_DICTATION = 0;
    static final int KIND_SUBTITLE = 1;
    static final int ENCODING_PCM16 = 2;

    private final int kind;
    private final AudioRecord record;
    private final int sampleRate;
    private final int channels;
    private final ErrorCallback onError;
    private final AtomicBoolean running = new AtomicBoolean(false);
    private Thread thread;

    PcmCapture(int kind, AudioRecord record, int sampleRate, int channels, ErrorCallback onError) {
        this.kind = kind;
        this.record = record;
        this.sampleRate = sampleRate;
        this.channels = channels;
        this.onError = onError;
    }

    /** Starts recording and spawns the reader thread. Returns false on failure. */
    boolean start() {
        if (running.get()) {
            return false;
        }
        try {
            record.startRecording();
            if (record.getRecordingState() != AudioRecord.RECORDSTATE_RECORDING) {
                releaseQuietly();
                return false;
            }
        } catch (Throwable t) {
            releaseQuietly();
            return false;
        }
        running.set(true);
        Thread t = new Thread(this::loop, "doubao-audio-" + kind);
        t.setDaemon(true);
        thread = t;
        try {
            t.start();
        } catch (Throwable t2) {
            running.set(false);
            releaseQuietly();
            return false;
        }
        return true;
    }

    private void loop() {
        // 20 ms chunks aligned to PCM16 frames.
        int bytesPerFrame = channels * 2;
        int frames = Math.max(1, sampleRate / 50);
        int chunk = frames * bytesPerFrame;
        byte[] buffer = new byte[chunk];
        boolean error = false;
        try {
            while (running.get()) {
                int read;
                try {
                    read = record.read(buffer, 0, chunk);
                } catch (Throwable t) {
                    error = running.get();
                    break;
                }
                if (read > 0) {
                    if (!running.get()) {
                        break;
                    }
                    try {
                        NativeBridge.feedAudio(
                                kind, sampleRate, channels, ENCODING_PCM16,
                                buffer, 0, read);
                    } catch (Throwable t) {
                        error = running.get();
                        break;
                    }
                } else if (read < 0) {
                    error = running.get();
                    break;
                } else {
                    try {
                        Thread.sleep(5);
                    } catch (InterruptedException e) {
                        Thread.currentThread().interrupt();
                        break;
                    }
                }
            }
        } finally {
            running.set(false);
            try {
                record.stop();
            } catch (Throwable ignored) {
                // Already stopped or released.
            }
            try {
                record.release();
            } catch (Throwable ignored) {
                // Best-effort cleanup.
            }
        }
        if (error) {
            ErrorCallback cb = onError;
            if (cb != null) {
                try {
                    cb.onError();
                } catch (Throwable ignored) {
                    // Ignore callback failures.
                }
            }
        }
    }

    /** Signals the reader thread to stop and unblocks a pending read. */
    void stop() {
        running.set(false);
        try {
            record.stop();
        } catch (Throwable ignored) {
            // Record may already have been released by the reader thread.
        }
    }

    private void releaseQuietly() {
        running.set(false);
        try {
            record.release();
        } catch (Throwable ignored) {
            // Best-effort cleanup.
        }
    }

    boolean isRunning() {
        return running.get();
    }

    Thread getThread() {
        return thread;
    }
}
