#include <jni.h>
#include <stdint.h>
#include <stdlib.h>

/*
 * JNI entry points for com.dbasr.doubaoime.NativeBridge.
 *
 * All state and blocking work lives in Go. These wrappers only translate JNI
 * strings/byte arrays, copying input strings before Go returns and copying the
 * Java byte[] into a temporary heap buffer (GetByteArrayRegion) so no JNI
 * pointer is ever retained. Events are returned as malloc'd Go C strings and
 * released with GoBridgeFreeCString after NewStringUTF.
 */

/* Keep in sync with maxFeedChunkBytes in bridge.go. */
#define MAX_FEED_CHUNK_BYTES (1 << 20)

extern int GoBridgeInit(char *filesDir, char *configJSON);
extern char *GoBridgePollEvent(int timeoutMs);
extern void GoBridgeFreeCString(char *p);
extern void GoBridgeConfigure(char *configJSON);
extern void GoBridgeEnsureCredentials(void);
extern void GoBridgeStartDictation(long long targetToken);
extern void GoBridgeStopDictation(void);
extern void GoBridgeCancelDictation(void);
extern long long GoBridgeToggleSubtitle(void);
extern void GoBridgeStopSubtitle(void);
extern void GoBridgeFeedAudio(int kind, int sampleRate, int channels, int encoding, char *data, int length);
extern void GoBridgeDeliveryForegroundResult(long long requestID, long long foregroundToken);
extern void GoBridgeDeliveryInsertResult(long long requestID, int inserted, char *reason);
extern void GoBridgeDeliveryCopyResult(long long requestID, int copied);
extern void GoBridgeDeliveryToastResult(long long requestID, int shown);
extern void GoBridgeShutdown(void);

JNIEXPORT jboolean JNICALL
Java_com_dbasr_doubaoime_NativeBridge_init(JNIEnv *env, jclass clazz, jstring filesDir, jstring configJson) {
    (void)clazz;
    if (configJson == NULL) {
        return JNI_FALSE;
    }
    const char *cfg = (*env)->GetStringUTFChars(env, configJson, NULL);
    if (cfg == NULL) {
        return JNI_FALSE;
    }
    const char *dir = NULL;
    if (filesDir != NULL) {
        dir = (*env)->GetStringUTFChars(env, filesDir, NULL);
    }
    int ok = GoBridgeInit((char *)dir, (char *)cfg);
    if (dir != NULL) {
        (*env)->ReleaseStringUTFChars(env, filesDir, dir);
    }
    (*env)->ReleaseStringUTFChars(env, configJson, cfg);
    return ok ? JNI_TRUE : JNI_FALSE;
}

JNIEXPORT jstring JNICALL
Java_com_dbasr_doubaoime_NativeBridge_pollEvent(JNIEnv *env, jclass clazz, jint timeoutMs) {
    (void)clazz;
    char *event = GoBridgePollEvent((int)timeoutMs);
    if (event == NULL) {
        return NULL;
    }
    jstring result = (*env)->NewStringUTF(env, event);
    GoBridgeFreeCString(event);
    return result;
}

JNIEXPORT void JNICALL
Java_com_dbasr_doubaoime_NativeBridge_configure(JNIEnv *env, jclass clazz, jstring configJson) {
    (void)clazz;
    if (configJson == NULL) {
        return;
    }
    const char *cfg = (*env)->GetStringUTFChars(env, configJson, NULL);
    if (cfg == NULL) {
        return;
    }
    GoBridgeConfigure((char *)cfg);
    (*env)->ReleaseStringUTFChars(env, configJson, cfg);
}

JNIEXPORT void JNICALL
Java_com_dbasr_doubaoime_NativeBridge_ensureCredentials(JNIEnv *env, jclass clazz) {
    (void)env;
    (void)clazz;
    GoBridgeEnsureCredentials();
}

JNIEXPORT void JNICALL
Java_com_dbasr_doubaoime_NativeBridge_startDictation(JNIEnv *env, jclass clazz, jlong targetToken) {
    (void)env;
    (void)clazz;
    GoBridgeStartDictation((long long)targetToken);
}

JNIEXPORT void JNICALL
Java_com_dbasr_doubaoime_NativeBridge_stopDictation(JNIEnv *env, jclass clazz) {
    (void)env;
    (void)clazz;
    GoBridgeStopDictation();
}

JNIEXPORT void JNICALL
Java_com_dbasr_doubaoime_NativeBridge_cancelDictation(JNIEnv *env, jclass clazz) {
    (void)env;
    (void)clazz;
    GoBridgeCancelDictation();
}

JNIEXPORT jlong JNICALL
Java_com_dbasr_doubaoime_NativeBridge_toggleSubtitle(JNIEnv *env, jclass clazz) {
    (void)env;
    (void)clazz;
    return (jlong)GoBridgeToggleSubtitle();
}

JNIEXPORT void JNICALL
Java_com_dbasr_doubaoime_NativeBridge_stopSubtitle(JNIEnv *env, jclass clazz) {
    (void)env;
    (void)clazz;
    GoBridgeStopSubtitle();
}

JNIEXPORT void JNICALL
Java_com_dbasr_doubaoime_NativeBridge_feedAudio(
        JNIEnv *env, jclass clazz,
        jint kind, jint sampleRate, jint channels, jint encoding,
        jbyteArray data, jint offset, jint length) {
    (void)clazz;
    if (data == NULL || offset < 0 || length <= 0) {
        return;
    }
    if (encoding != 2 || (kind != 0 && kind != 1)) {
        return;
    }
    if (length > MAX_FEED_CHUNK_BYTES) {
        return;
    }
    jsize total = (*env)->GetArrayLength(env, data);
    if (total < 0) {
        return;
    }
    if ((jlong)offset + (jlong)length > (jlong)total) {
        return;
    }
    char *buf = (char *)malloc((size_t)length);
    if (buf == NULL) {
        return;
    }
    (*env)->GetByteArrayRegion(env, data, offset, length, (jbyte *)buf);
    if ((*env)->ExceptionCheck(env)) {
        (*env)->ExceptionClear(env);
        free(buf);
        return;
    }
    GoBridgeFeedAudio((int)kind, (int)sampleRate, (int)channels, (int)encoding, buf, (int)length);
    free(buf);
}

JNIEXPORT void JNICALL
Java_com_dbasr_doubaoime_NativeBridge_deliveryForegroundResult(
        JNIEnv *env, jclass clazz, jlong requestId, jlong foregroundToken) {
    (void)env;
    (void)clazz;
    GoBridgeDeliveryForegroundResult((long long)requestId, (long long)foregroundToken);
}

JNIEXPORT void JNICALL
Java_com_dbasr_doubaoime_NativeBridge_deliveryInsertResult(
        JNIEnv *env, jclass clazz, jlong requestId, jboolean inserted, jstring reason) {
    (void)clazz;
    const char *reasonUtf = NULL;
    if (reason != NULL) {
        reasonUtf = (*env)->GetStringUTFChars(env, reason, NULL);
        if (reasonUtf == NULL) {
            return;
        }
    }
    GoBridgeDeliveryInsertResult((long long)requestId, inserted ? 1 : 0, (char *)reasonUtf);
    if (reasonUtf != NULL) {
        (*env)->ReleaseStringUTFChars(env, reason, reasonUtf);
    }
}

JNIEXPORT void JNICALL
Java_com_dbasr_doubaoime_NativeBridge_deliveryCopyResult(
        JNIEnv *env, jclass clazz, jlong requestId, jboolean copied) {
    (void)env;
    (void)clazz;
    GoBridgeDeliveryCopyResult((long long)requestId, copied ? 1 : 0);
}

JNIEXPORT void JNICALL
Java_com_dbasr_doubaoime_NativeBridge_deliveryToastResult(
        JNIEnv *env, jclass clazz, jlong requestId, jboolean shown) {
    (void)env;
    (void)clazz;
    GoBridgeDeliveryToastResult((long long)requestId, shown ? 1 : 0);
}

JNIEXPORT void JNICALL
Java_com_dbasr_doubaoime_NativeBridge_shutdown(JNIEnv *env, jclass clazz) {
    (void)env;
    (void)clazz;
    GoBridgeShutdown();
}
