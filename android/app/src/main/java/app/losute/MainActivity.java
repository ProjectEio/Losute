package app.losute;

import android.Manifest;
import android.annotation.SuppressLint;
import android.app.Activity;
import android.content.Intent;
import android.content.pm.PackageManager;
import android.graphics.Color;
import android.net.VpnService;
import android.os.Build;
import android.os.Bundle;
import android.provider.Settings;
import android.view.Gravity;
import android.view.View;
import android.view.WindowInsets;
import android.view.WindowInsetsController;
import android.widget.FrameLayout;
import android.widget.TextView;

import java.lang.ref.WeakReference;

public final class MainActivity extends Activity {
    private static final int VPN = 10, NOTIFICATIONS = 12;
    private static final int PAPER = Color.rgb(255, 252, 253);
    private DashboardView dashboard;
    private boolean keyboard;
    private String safeInsets = "0,0,0,0";
    private Core.Pending permission;

    @Override protected void onCreate(Bundle state) {
        super.onCreate(state);
        FrameLayout content = new FrameLayout(this);
        content.setBackgroundColor(PAPER);
        if (Build.VERSION.SDK_INT >= 30) {
            getWindow().setDecorFitsSystemWindows(false);
            content.setOnApplyWindowInsetsListener(this::applyInsets);
        }
        TextView startup = startupView();
        content.addView(startup, new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT, FrameLayout.LayoutParams.WRAP_CONTENT, Gravity.CENTER));
        setContentView(content);
        if (Build.VERSION.SDK_INT >= 30) {
            WindowInsetsController controller = getWindow().getInsetsController();
            if (controller != null) {
                int light = WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS
                        | WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS;
                controller.setSystemBarsAppearance(light, light);
            }
        }
        Core.activity = new WeakReference<>(this);
        new Thread(() -> {
            String url = Core.start(getFilesDir().getAbsolutePath(), deviceName());
            runOnUiThread(() -> showDashboard(content, startup, url));
        }, "Losute-start").start();
    }

    @android.annotation.TargetApi(30)
    private WindowInsets applyInsets(View v, WindowInsets insets) {
        android.graphics.Insets bars = insets.getInsets(WindowInsets.Type.systemBars()
                | WindowInsets.Type.displayCutout());
        android.graphics.Insets ime = insets.getInsets(WindowInsets.Type.ime());
        keyboard = insets.isVisible(WindowInsets.Type.ime());
        v.setPadding(0, 0, 0, keyboard ? ime.bottom : 0);
        float density = getResources().getDisplayMetrics().density;
        int top = Math.round(bars.top / density);
        int right = Math.round(bars.right / density);
        int bottom = keyboard ? 0 : Math.round(bars.bottom / density);
        int left = Math.round(bars.left / density);
        safeInsets = top + "," + right + "," + bottom + "," + left;
        if (dashboard != null) dashboard.viewport(safeInsets, keyboard);
        return WindowInsets.CONSUMED;
    }

    private TextView startupView() {
        TextView startup = new TextView(this);
        startup.setGravity(Gravity.CENTER);
        startup.setText("Losute");
        startup.setTextSize(26);
        startup.setTextColor(Color.rgb(74, 61, 71));
        android.graphics.drawable.Drawable logo = getDrawable(R.drawable.losute);
        int size = Math.round(80 * getResources().getDisplayMetrics().density);
        logo.setBounds(0, 0, size, size);
        startup.setCompoundDrawables(null, logo, null, null);
        startup.setCompoundDrawablePadding(size / 6);
        return startup;
    }

    private void showDashboard(FrameLayout content, TextView startup, String url) {
        if (isDestroyed() || isFinishing()) return;
        if (url == null) {
            startup.setText("启动失败，请重新打开 Losute");
            return;
        }
        dashboard = new DashboardView(this, content, startup, url, PAPER);
        dashboard.viewport(safeInsets, keyboard);
    }

    private String deviceName() {
        String name = Settings.Global.getString(getContentResolver(), Settings.Global.DEVICE_NAME);
        if (name != null && !name.trim().isEmpty()) return name.trim();
        return Build.MODEL != null && !Build.MODEL.trim().isEmpty() ? Build.MODEL.trim() : "Android";
    }

    void prepareNetwork(Core.Pending request) {
        try {
            if (request.vpn) {
                Intent consent = VpnService.prepare(this);
                if (consent != null) {
                    permission = request;
                    startActivityForResult(consent, VPN);
                    return;
                }
            }
            startNetwork(request);
        } catch (RuntimeException error) {
            request.complete(-1);
        }
    }

    private void startNetwork(Core.Pending request) {
        if (request != Core.pending) return;
        try {
            startForegroundService(new Intent(this, NetworkService.class).setAction(NetworkService.START));
        } catch (RuntimeException error) {
            request.complete(-1);
            return;
        }
        if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS)
                != PackageManager.PERMISSION_GRANTED && !getPreferences(MODE_PRIVATE).getBoolean("asked", false)) {
            getPreferences(MODE_PRIVATE).edit().putBoolean("asked", true).apply();
            requestPermissions(new String[]{Manifest.permission.POST_NOTIFICATIONS}, NOTIFICATIONS);
        }
    }

    @Override protected void onActivityResult(int code, int result, Intent data) {
        super.onActivityResult(code, result, data);
        if (code == UpdateExport.REQUEST && result == RESULT_OK && data != null) {
            UpdateExport.save(this, data.getData());
        }
        if (code == VPN && permission != null) {
            Core.Pending request = permission;
            permission = null;
            if (result == RESULT_OK) startNetwork(request);
            else request.complete(1);
        }
        if (code == PhotoPicker.REQUEST && dashboard != null) dashboard.photoResult(result, data);
    }

    // API 33+ uses OnBackInvokedCallback registered in DashboardBridge.
    @SuppressWarnings("deprecation")
    @SuppressLint("GestureBackNavigation")
    @Override public void onBackPressed() {
        if (dashboard == null || !dashboard.back()) moveTaskToBack(true);
    }

    @Override protected void onDestroy() {
        if (Core.activity.get() == this) Core.activity.clear();
        if (permission != null) permission.complete(2);
        if (dashboard != null) dashboard.close();
        super.onDestroy();
    }
}
