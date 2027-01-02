package app.losute;

import android.net.Uri;

/** Assets share the dashboard authority. Only the main document receives the bridge. */
final class DashboardOrigin {
    final Uri uri;

    DashboardOrigin(Uri page) {
        uri = Uri.parse(page.getScheme() + "://" + page.getEncodedAuthority());
    }

    boolean accepts(Uri request) {
        return "http".equals(request.getScheme()) && uri.getScheme().equals(request.getScheme())
                && uri.getEncodedAuthority().equals(request.getEncodedAuthority());
    }

    boolean isDashboard(Uri request) {
        return accepts(request) && "/".equals(request.getPath());
    }
}
