#include <jni.h>
#include <stdlib.h>
#include <string.h>
#include "_cgo_export.h"

// Cache the app class on the Java class loader's thread. Native Go workers
// can then call it without relying on an Activity or thread-local JNIEnv.
static JavaVM *vm;
static jclass core;
static jmethodID prepare, establish, release, finish, links, notifyPeer;

JNIEXPORT jint JNICALL JNI_OnLoad(JavaVM *jvm, void *reserved) {
    JNIEnv *env = NULL;
    if ((*jvm)->GetEnv(jvm, (void **)&env, JNI_VERSION_1_6) != JNI_OK) return JNI_ERR;
    jclass cls = (*env)->FindClass(env, "app/losute/Core");
    if (!cls) return JNI_ERR;
    core = (*env)->NewGlobalRef(env, cls);
    if (!core) return JNI_ERR;
    static const struct {
        jmethodID *id;
        const char *name;
        const char *signature;
    } methods[] = {
        {&prepare, "prepare", "(I)I"},
        {&establish, "establish", "(III)I"},
        {&release, "release", "()V"},
        {&finish, "finish", "()V"},
        {&links, "networkLinks", "()Ljava/lang/String;"},
        {&notifyPeer, "notifyPeer", "(Ljava/lang/String;Ljava/lang/String;)V"},
    };
    for (size_t i = 0; i < sizeof(methods) / sizeof(methods[0]); ++i) {
        jmethodID id = (*env)->GetStaticMethodID(env, core, methods[i].name, methods[i].signature);
        // A failed lookup leaves a pending Java exception. Stop before the next lookup.
        if (!id) {
            (*env)->DeleteGlobalRef(env, core);
            core = NULL;
            return JNI_ERR;
        }
        *methods[i].id = id;
    }
    vm = jvm;
    return JNI_VERSION_1_6;
}

JNIEXPORT jstring JNICALL Java_app_losute_Core_start(JNIEnv *env, jclass cls, jstring dir, jstring deviceName) {
    const char *path = (*env)->GetStringUTFChars(env, dir, NULL);
    if (!path) return NULL;
    const jchar *name = (*env)->GetStringChars(env, deviceName, NULL);
    char *url = NULL;
    if (name) {
        url = startDashboard((char *)path, (uint16_t *)name, (*env)->GetStringLength(env, deviceName));
        (*env)->ReleaseStringChars(env, deviceName, name);
    }
    (*env)->ReleaseStringUTFChars(env, dir, path);
    if (!url) return NULL;
    jstring result = (*env)->NewStringUTF(env, url);
    free(url);
    return result;
}

JNIEXPORT jboolean JNICALL Java_app_losute_Core_isInvitation(JNIEnv *env, jclass cls, jstring code) {
    const char *text = (*env)->GetStringUTFChars(env, code, NULL);
    if (!text) return JNI_FALSE;
    int valid = isPublicInvitation((char *)text);
    (*env)->ReleaseStringUTFChars(env, code, text);
    return valid ? JNI_TRUE : JNI_FALSE;
}

JNIEXPORT void JNICALL Java_app_losute_Core_disconnect(JNIEnv *env, jclass cls) {
    disconnectNetwork();
}

JNIEXPORT void JNICALL Java_app_losute_Core_networkChanged(JNIEnv *env, jclass cls) {
    notifyNetworkChanged();
}

// Only detach threads this callback attached. A Java caller owns its JNIEnv.
static JNIEnv *callback_env(int *attached) {
    JNIEnv *env = NULL;
    jint status = (*vm)->GetEnv(vm, (void **)&env, JNI_VERSION_1_6);
    *attached = status == JNI_EDETACHED;
    if (*attached) status = (*vm)->AttachCurrentThread(vm, &env, NULL);
    return status == JNI_OK ? env : NULL;
}

static int end_callback(JNIEnv *env, int attached) {
    int failed = (*env)->ExceptionCheck(env);
    if (failed) (*env)->ExceptionClear(env);
    if (attached) (*vm)->DetachCurrentThread(vm);
    return failed;
}

char *network_links(void) {
    int attached;
    JNIEnv *env = callback_env(&attached);
    if (!env) return NULL;
    char *copy = NULL;
    jstring data = (jstring)(*env)->CallStaticObjectMethod(env, core, links);
    if (!(*env)->ExceptionCheck(env) && data) {
        const char *text = (*env)->GetStringUTFChars(env, data, NULL);
        if (text) {
            copy = strdup(text);
            (*env)->ReleaseStringUTFChars(env, data, text);
        }
        (*env)->DeleteLocalRef(env, data);
    }
    end_callback(env, attached);
    return copy;
}

static int callback(jmethodID method, int a, int b, int c) {
    int attached;
    JNIEnv *env = callback_env(&attached);
    if (!env) return -1;
    int result = 0;
    if (method == prepare) result = (*env)->CallStaticIntMethod(env, core, method, a);
    else if (method == establish) result = (*env)->CallStaticIntMethod(env, core, method, a, b, c);
    else (*env)->CallStaticVoidMethod(env, core, method);
    return end_callback(env, attached) ? -1 : result;
}

int prepare_network(int vpn) { return callback(prepare, vpn, 0, 0); }
int establish_vpn(int subnet, int slot, int mtu) { return callback(establish, subnet, slot, mtu); }
void release_network(void) { callback(release, 0, 0, 0); }
void finish_app(void) { callback(finish, 0, 0, 0); }

void notify_peer(const uint16_t *title, int title_len, const uint16_t *body, int body_len) {
    int attached;
    JNIEnv *env = callback_env(&attached);
    if (!env) return;
    jstring jt = (*env)->NewString(env, title, title_len);
    jstring jb = jt ? (*env)->NewString(env, body, body_len) : NULL;
    if (jb) (*env)->CallStaticVoidMethod(env, core, notifyPeer, jt, jb);
    if (jt) (*env)->DeleteLocalRef(env, jt);
    if (jb) (*env)->DeleteLocalRef(env, jb);
    end_callback(env, attached);
}
