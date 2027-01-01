package app.losute;

import android.app.Activity;
import android.content.Context;
import android.content.Intent;
import android.net.Uri;
import android.os.Handler;
import android.os.Looper;
import android.widget.Toast;

import java.io.File;
import java.io.FileInputStream;
import java.io.IOException;
import java.io.OutputStream;

/** Save the verified APK via the system picker without requesting storage or install privileges. */
final class UpdateExport {
    static final int REQUEST = 13;
    private static final String NAME = "Losute-Android-arm64.apk";

    private UpdateExport() {}

    static void choose(Activity activity) {
        Intent save = new Intent(Intent.ACTION_CREATE_DOCUMENT)
                .addCategory(Intent.CATEGORY_OPENABLE)
                .setType("application/vnd.android.package-archive")
                .putExtra(Intent.EXTRA_TITLE, NAME);
        activity.startActivityForResult(save, REQUEST);
    }

    static void save(Activity activity, Uri uri) {
        if (uri == null || !"content".equals(uri.getScheme())) return;
        Context context = activity.getApplicationContext();
        new Thread(() -> {
            boolean success = copy(context, uri);
            new Handler(Looper.getMainLooper()).post(() -> Toast.makeText(context,
                    success ? "已保存 Losute 更新包" : "无法保存更新包，请重试", Toast.LENGTH_LONG).show());
        }, "Losute-Export").start();
    }

    private static boolean copy(Context context, Uri uri) {
        File verified = new File(context.getFilesDir(), "Losute/" + NAME);
        try (FileInputStream input = new FileInputStream(verified);
             OutputStream output = context.getContentResolver().openOutputStream(uri, "wt")) {
            if (output == null) return false;
            byte[] buffer = new byte[65536];
            int length;
            while ((length = input.read(buffer)) != -1) output.write(buffer, 0, length);
        } catch (IOException | RuntimeException error) {
            return false;
        }
        return true;
    }
}
