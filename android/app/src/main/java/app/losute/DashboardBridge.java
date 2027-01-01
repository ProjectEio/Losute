package app.losute;

import android.annotation.SuppressLint;
import android.app.Activity;
import android.content.ClipData;
import android.content.ClipDescription;
import android.content.ClipboardManager;
import android.content.Intent;
import android.net.Uri;
import android.os.Build;
import android.os.PersistableBundle;
import android.webkit.WebMessage;
import android.webkit.WebMessagePort;
import android.webkit.WebView;
import android.window.OnBackInvokedCallback;
import android.window.OnBackInvokedDispatcher;

import org.json.JSONException;
import org.json.JSONObject;

/** Private message channel to the single, local top-level dashboard. */
final class DashboardBridge {
    private final Activity activity;
    private final Uri origin;
    private WebMessagePort channel;
    private boolean canGoBack, keyboard;
    private String safeInsets = "0,0,0,0";
    private Runnable unregister;

    DashboardBridge(Activity activity, Uri page) {
        this.activity = activity;
        origin = Uri.parse(page.getScheme() + "://" + page.getEncodedAuthority());
    }

    void attach(WebView web, String url) {
        detach();
        if (url == null) return;
        Uri page = Uri.parse(url);
        if (!origin.getScheme().equals(page.getScheme())
                || !origin.getEncodedAuthority().equals(page.getEncodedAuthority())
                || !"/".equals(page.getPath())) return;
        WebMessagePort[] pipe = web.createWebMessageChannel();
        channel = pipe[0];
        channel.setWebMessageCallback(new WebMessagePort.WebMessageCallback() {
            @Override public void onMessage(WebMessagePort port, WebMessage message) {
                if (port != channel || activity.isDestroyed() || activity.isFinishing()) return;
                handle(message.getData());
            }
        });
        web.postWebMessage(new WebMessage("losute-android", new WebMessagePort[]{pipe[1]}), origin);
        if (Build.VERSION.SDK_INT >= 30) {
            send("insets:" + safeInsets);
            send(keyboard ? "ime-open" : "ime-closed");
        }
    }

    void detach() {
        listenBack(false);
        if (channel != null) channel.close();
        channel = null;
    }

    void insets(String value) {
        if (value.equals(safeInsets)) return;
        safeInsets = value;
        send("insets:" + safeInsets);
    }

    void keyboard(boolean shown) {
        if (keyboard == shown) return;
        keyboard = shown;
        send(shown ? "ime-open" : "ime-closed");
    }

    private void listenBack(boolean enabled) {
        if (canGoBack == enabled) return;
        canGoBack = enabled;
        if (unregister != null) {
            unregister.run();
            unregister = null;
        }
        if (enabled && Build.VERSION.SDK_INT >= 33) unregister = registerBack();
    }

    @android.annotation.TargetApi(33)
    private Runnable registerBack() {
        OnBackInvokedDispatcher dispatcher = activity.getOnBackInvokedDispatcher();
        OnBackInvokedCallback callback = this::back;
        dispatcher.registerOnBackInvokedCallback(OnBackInvokedDispatcher.PRIORITY_DEFAULT, callback);
        return () -> dispatcher.unregisterOnBackInvokedCallback(callback);
    }

    boolean back() {
        if (!canGoBack || channel == null) return false;
        send("back");
        return true;
    }

    private void send(String data) {
        if (channel != null) channel.postMessage(new WebMessage(data));
    }

    // No clipboard listeners or automatic reads. A tap on Paste requests only
    // an invitation. Never pass unrelated clipboard data back into the page.
    private String readInvitation() {
        ClipData clip = activity.getSystemService(ClipboardManager.class).getPrimaryClip();
        if (clip == null || clip.getItemCount() == 0) return "";
        CharSequence text = clip.getItemAt(0).getText();
        if (text == null || text.length() > 512) return "";
        String code = text.toString().trim();
        return Core.isInvitation(code) ? code : "";
    }

    @SuppressLint("InlinedApi")
    private static void setSensitiveClipExtra(PersistableBundle extras) {
        extras.putBoolean(ClipDescription.EXTRA_IS_SENSITIVE, true);
    }

    private void handle(String raw) {
        if (raw == null || raw.length() > 1024) return;
        if ("listen".equals(raw) || "root".equals(raw)) {
            listenBack("listen".equals(raw));
            return;
        }
        try {
            JSONObject request = new JSONObject(raw);
            JSONObject response = new JSONObject().put("id", request.getInt("id"));
            if (activity.hasWindowFocus()) applyRequest(request, response);
            send(response.toString());
        } catch (JSONException ignored) {
            // An incomplete request has no effect.
        }
    }

    private void applyRequest(JSONObject request, JSONObject response) throws JSONException {
        try {
            String result = dispatch(request);
            if (result != null) response.put("value", result);
        } catch (RuntimeException ignored) {
            // No clipboard / share target. The UI offers manual selection.
        }
    }

    // A reply with only the request ID tells the page the operation failed.
    private String dispatch(JSONObject request) throws JSONException {
        String text = request.optString("text");
        switch (request.getString("action")) {
            case "saveUpdate":
                UpdateExport.choose(activity);
                return "ok";
            case "paste":
                return readInvitation();
            case "copy":
                if (text.isEmpty() || text.length() > 512) return null;
                copy(text, request.optBoolean("sensitive"));
                return "ok";
            case "share":
                if (!Core.isInvitation(text)) return null;
                Intent share = new Intent(Intent.ACTION_SEND).setType("text/plain")
                        .putExtra(Intent.EXTRA_TEXT, text);
                activity.startActivity(Intent.createChooser(share, "分享邀请码"));
                return "ok";
            default:
                return null;
        }
    }

    private void copy(String text, boolean sensitive) {
        ClipData clip = ClipData.newPlainText("Losute", text);
        if (sensitive) {
            PersistableBundle extras = new PersistableBundle();
            setSensitiveClipExtra(extras);
            clip.getDescription().setExtras(extras);
        }
        activity.getSystemService(ClipboardManager.class).setPrimaryClip(clip);
    }
}
