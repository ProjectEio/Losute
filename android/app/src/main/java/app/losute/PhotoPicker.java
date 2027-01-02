package app.losute;

import android.app.Activity;
import android.content.ActivityNotFoundException;
import android.content.Intent;
import android.net.Uri;
import android.webkit.ValueCallback;
import android.webkit.WebChromeClient;
import android.webkit.WebView;

/** Owns the pending WebView callback until selection, cancellation or teardown. */
final class PhotoPicker extends WebChromeClient {
    static final int REQUEST = 11;
    private final Activity activity;
    private ValueCallback<Uri[]> pending;

    PhotoPicker(Activity activity) {
        this.activity = activity;
    }

    @Override public boolean onShowFileChooser(WebView view, ValueCallback<Uri[]> callback, FileChooserParams params) {
        cancel();
        pending = callback;
        Intent open = new Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE)
                .setType("image/*").putExtra(Intent.EXTRA_MIME_TYPES, new String[]{"image/png", "image/jpeg", "image/webp"});
        try {
            activity.startActivityForResult(open, REQUEST);
        } catch (ActivityNotFoundException unavailable) {
            cancel();
        }
        return true;
    }

    void finish(int result, Intent data) {
        Uri image = result == Activity.RESULT_OK && data != null ? data.getData() : null;
        complete(image != null && "content".equals(image.getScheme()) ? new Uri[]{image} : null);
    }

    void cancel() {
        complete(null);
    }

    private void complete(Uri[] images) {
        ValueCallback<Uri[]> callback = pending;
        pending = null;
        if (callback != null) callback.onReceiveValue(images);
    }
}
