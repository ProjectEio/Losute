package app.losute;

import android.annotation.SuppressLint;
import android.app.Activity;
import android.content.Intent;
import android.graphics.Bitmap;
import android.net.Uri;
import android.view.View;
import android.webkit.WebResourceRequest;
import android.webkit.WebResourceResponse;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.FrameLayout;

import java.io.ByteArrayInputStream;

/** Owns the local dashboard and all resources tied to its WebView. */
final class DashboardView extends WebViewClient {
    private final Activity activity;
    private final FrameLayout content;
    private final View startup;
    private final DashboardOrigin origin;
    private final DashboardBridge bridge;
    private final PhotoPicker photos;
    private final WebView view;
    private boolean closed;

    @SuppressLint("SetJavaScriptEnabled")
    DashboardView(Activity activity, FrameLayout content, View startup, String url, int background) {
        this.activity = activity;
        this.content = content;
        this.startup = startup;
        origin = new DashboardOrigin(Uri.parse(url));
        bridge = new DashboardBridge(activity, origin);
        photos = new PhotoPicker(activity);
        view = new WebView(activity);
        view.setOverScrollMode(View.OVER_SCROLL_NEVER);
        view.setVerticalScrollBarEnabled(false);
        view.setHorizontalScrollBarEnabled(false);
        view.setBackgroundColor(background);
        WebSettings settings = view.getSettings();
        settings.setJavaScriptEnabled(true);
        settings.setDomStorageEnabled(true);
        settings.setAllowFileAccess(false);
        settings.setAllowContentAccess(false);
        settings.setCacheMode(WebSettings.LOAD_NO_CACHE);
        settings.setMixedContentMode(WebSettings.MIXED_CONTENT_NEVER_ALLOW);
        view.setWebViewClient(this);
        view.setWebChromeClient(photos);
        content.addView(view, 0);
        view.setVisibility(View.INVISIBLE);
        view.loadUrl(url);
    }

    @Override public void onPageStarted(WebView web, String url, Bitmap favicon) {
        bridge.detach();
    }

    @Override public void onPageFinished(WebView web, String url) {
        if (closed || web != view || activity.isDestroyed() || activity.isFinishing()) return;
        bridge.attach(web, url);
        if (startup.getParent() == content) {
            content.removeView(startup);
            web.setVisibility(View.VISIBLE);
        }
    }

    @Override public boolean shouldOverrideUrlLoading(WebView web, WebResourceRequest request) {
        return !origin.accepts(request.getUrl());
    }

    @Override public WebResourceResponse shouldInterceptRequest(WebView web, WebResourceRequest request) {
        if (origin.accepts(request.getUrl())) return null;
        return new WebResourceResponse("text/plain", "utf-8", new ByteArrayInputStream(new byte[0]));
    }

    void viewport(String safeInsets, boolean keyboard) {
        bridge.insets(safeInsets);
        bridge.keyboard(keyboard);
    }

    boolean back() {
        return bridge.back();
    }

    void photoResult(int result, Intent data) {
        photos.finish(result, data);
    }

    void close() {
        if (closed) return;
        closed = true;
        photos.cancel();
        bridge.detach();
        content.removeView(view);
        view.destroy();
    }
}
