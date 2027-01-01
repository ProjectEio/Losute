package app.losute;

import android.os.Handler;
import android.os.Looper;

import java.lang.ref.WeakReference;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

/** JNI callbacks never block the main thread or keep a destroyed Activity alive. */
final class Core {
    static {
        System.loadLibrary("losute");
    }

    static native String start(String filesDir, String deviceName);
    static native void disconnect();
    static native void networkChanged();
    static native boolean isInvitation(String code);

    static final Handler main = new Handler(Looper.getMainLooper());
    static WeakReference<MainActivity> activity = new WeakReference<>(null);
    static volatile NetworkService service;
    static Pending pending;

    static final class Pending {
        final boolean vpn;
        final CountDownLatch ready = new CountDownLatch(1);
        volatile int result = -1;

        Pending(boolean vpn) {
            this.vpn = vpn;
        }

        void complete(int value) {
            if (pending != this) return;
            pending = null;
            result = value;
            ready.countDown();
        }
    }

    // Called on a Go worker. The HTTP action is serialized so only one
    // authorization or foreground-service start can be pending at a time.
    static int prepare(int vpn) {
        Pending request = new Pending(vpn != 0);
        main.post(() -> {
            pending = request;
            MainActivity owner = activity.get();
            if (owner == null || owner.isFinishing() || owner.isDestroyed()) {
                request.complete(2);
                return;
            }
            owner.prepareNetwork(request);
        });
        try {
            if (request.ready.await(90, TimeUnit.SECONDS)) return request.result;
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
        main.post(() -> request.complete(2));
        return 2;
    }

    static int establish(int subnet, int slot, int mtu) {
        NetworkService active = service;
        if (active == null || subnet < 0 || subnet > 255 || slot < 1 || slot > 254) return -1;
        return active.establish(subnet, slot, mtu);
    }

    static void notifyPeer(String title, String body) {
        NetworkService active = service;
        if (active != null) active.notifyPeer(title, body);
    }

    static String networkLinks() {
        return NetworkLinks.read(service);
    }

    static void release() {
        main.post(() -> {
            NetworkService active = service;
            if (active != null) active.release();
        });
    }

    static void finish() {
        main.post(() -> {
            MainActivity owner = activity.get();
            if (owner != null) owner.finishAndRemoveTask();
        });
    }

    private Core() {}
}
