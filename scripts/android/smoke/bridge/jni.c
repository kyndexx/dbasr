#include <jni.h>
#include <stdint.h>

extern char *GoOpusHello(void);
extern void GoFreeCString(char *p);

JNIEXPORT jstring JNICALL Java_com_dbasr_hellojni_MainActivity_nativeHello(JNIEnv *env, jclass clazz) {
    (void)clazz;
    char *result = GoOpusHello();
    jstring out = (*env)->NewStringUTF(env, result);
    GoFreeCString(result);
    return out;
}
