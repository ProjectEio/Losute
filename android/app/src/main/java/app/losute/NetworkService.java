package app.losute;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.net.ConnectivityManager;
import android.net.LinkProperties;
import android.net.Network;
import android.net.VpnService;
import android.os.Build;
import android.os.ParcelFileDescriptor;
import android.system.OsConstants;

import java.util.concurrent.atomic.AtomicInteger;

public final class NetworkService extends VpnService {
    static final String START = "app.losute.START";
    private static final String LEAVE = "app.losute.LEAVE";
    private static final String CHANNEL = "network";
    private static final String PEER_CHANNEL = "peers";
    private static final AtomicInteger peerNoticeId = new AtomicInteger(100);
    private volatile boolean vpn;
    private ConnectivityManager.NetworkCallback networkCallback;
    private final Runnable notifyNetwork = Core::networkChanged;

    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        String action = intent == null ? null : intent.getAction();
        if (LEAVE.equals(action)) {
            Core.disconnect();
            return START_NOT_STICKY;
        }
        Core.Pending request = Core.pending;
        if (!START.equals(action) || request == null) {
            if (Core.service != this) stopSelf();
            return START_NOT_STICKY;
        }
        vpn = request.vpn;
        try {
            startForeground(1, notification());
            Core.service = this;
            watchNetwork();
            request.complete(0);
        } catch (RuntimeException failed) {
            request.complete(-1);
            stopSelf();
        }
        return START_NOT_STICKY;
    }

    private PendingIntent openApp() {
        return PendingIntent.getActivity(this, 0, new Intent(this, MainActivity.class),
                PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
    }

    private Notification notification() {
        NotificationManager manager = getSystemService(NotificationManager.class);
        manager.createNotificationChannel(new NotificationChannel(CHANNEL, "组网服务",
                NotificationManager.IMPORTANCE_LOW));
        manager.createNotificationChannel(new NotificationChannel(PEER_CHANNEL, "成员动态",
                NotificationManager.IMPORTANCE_DEFAULT));
        Intent leave = new Intent(this, NetworkService.class).setAction(LEAVE);
        PendingIntent action = PendingIntent.getService(this, 1, leave, PendingIntent.FLAG_IMMUTABLE);
        return new Notification.Builder(this, CHANNEL)
                .setSmallIcon(R.drawable.ic_network)
                .setContentTitle("Losute · " + (vpn ? "网络隧道" : "反向代理"))
                .setContentText("运行中")
                .setContentIntent(openApp())
                .setOngoing(true)
                .setOnlyAlertOnce(true)
                .setCategory(Notification.CATEGORY_SERVICE)
                .addAction(new Notification.Action.Builder(null, "断开连接", action).build())
                .build();
    }

    void notifyPeer(String title, String body) {
        NotificationManager manager = getSystemService(NotificationManager.class);
        if (manager == null || !manager.areNotificationsEnabled()) return;
        Notification notice = new Notification.Builder(this, PEER_CHANNEL)
                .setSmallIcon(R.drawable.ic_network)
                .setContentTitle(title)
                .setContentText(body)
                .setContentIntent(openApp())
                .setAutoCancel(true)
                .setCategory(Notification.CATEGORY_STATUS)
                .build();
        manager.notify(peerNoticeId.incrementAndGet(), notice);
    }

    // Only the selected /24 belongs to Losute. All other routes and DNS
    // remain with Android. Excluding our UID keeps ICE and signaling outside.
    int establish(int subnet, int slot, int mtu) {
        if (!vpn || Core.service != this) return -1;
        String prefix = "10.0." + subnet + ".";
        try {
            Builder builder = new Builder()
                    .setSession("Losute · " + prefix + "0/24")
                    .setConfigureIntent(openApp())
                    .setMtu(mtu)
                    .setBlocking(false)
                    .addAddress(prefix + slot, 24)
                    .addRoute(prefix + "0", 24)
                    .allowFamily(OsConstants.AF_INET6)
                    .addDisallowedApplication(getPackageName());
            if (Build.VERSION.SDK_INT >= 29) builder.setMetered(false);
            ParcelFileDescriptor tun = builder.establish();
            return tun == null ? -1 : tun.detachFd();
        } catch (PackageManager.NameNotFoundException | RuntimeException error) {
            return -1;
        }
    }

    private void watchNetwork() {
        if (networkCallback != null) return;
        ConnectivityManager manager = getSystemService(ConnectivityManager.class);
        if (manager == null) return;
        ConnectivityManager.NetworkCallback cb = new ConnectivityManager.NetworkCallback() {
            private void trigger() {
                if (networkCallback != this) return;
                Core.main.removeCallbacks(notifyNetwork);
                Core.main.postDelayed(notifyNetwork, 400);
            }

            @Override public void onAvailable(Network network) {
                trigger();
            }

            @Override public void onLinkPropertiesChanged(Network network, LinkProperties linkProperties) {
                trigger();
            }

            @Override public void onLost(Network network) {
                trigger();
            }
        };
        try {
            manager.registerDefaultNetworkCallback(cb, Core.main);
            networkCallback = cb;
        } catch (RuntimeException ignored) {
            // Fall back to periodic discovery polling.
        }
    }

    private void unwatchNetwork() {
        Core.main.removeCallbacks(notifyNetwork);
        ConnectivityManager.NetworkCallback cb = networkCallback;
        networkCallback = null;
        if (cb == null) return;
        ConnectivityManager manager = getSystemService(ConnectivityManager.class);
        if (manager != null) {
            try {
                manager.unregisterNetworkCallback(cb);
            } catch (RuntimeException ignored) {
            }
        }
    }

    void release() {
        vpn = false;
        unwatchNetwork();
        if (Core.service == this) Core.service = null;
        stopForeground(STOP_FOREGROUND_REMOVE);
        stopSelf();
    }

    @Override public void onRevoke() {
        if (vpn && Core.service == this) Core.disconnect();
    }

    @Override public void onDestroy() {
        unwatchNetwork();
        if (Core.service == this) {
            Core.service = null;
            Core.disconnect();
        }
        super.onDestroy();
    }
}
