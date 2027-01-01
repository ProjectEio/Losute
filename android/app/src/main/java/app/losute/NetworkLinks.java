package app.losute;

import android.content.Context;
import android.net.ConnectivityManager;
import android.net.LinkAddress;
import android.net.LinkProperties;
import android.net.Network;
import android.net.RouteInfo;
import android.os.Build;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

import java.net.Inet4Address;
import java.net.InetAddress;

/** Read the OS view on a worker thread. Never open a socket or change network preference. */
final class NetworkLinks {
    private NetworkLinks() {}

    static String read(Context context) {
        if (context == null) return null;
        ConnectivityManager manager = context.getSystemService(ConnectivityManager.class);
        if (manager == null) return null;
        try {
            Network active = manager.getActiveNetwork();
            if (active == null) return null;
            LinkProperties link = manager.getLinkProperties(active);
            if (link == null) return null;
            JSONArray links = new JSONArray().put(describe(link));
            return new JSONObject().put("RoutesKnown", true).put("Links", links).toString();
        } catch (SecurityException | JSONException unavailable) {
            return null;
        }
    }

    private static JSONObject describe(LinkProperties link) throws JSONException {
        JSONObject item = new JSONObject().put("Name", link.getInterfaceName());
        JSONArray addresses = new JSONArray();
        for (LinkAddress address : link.getLinkAddresses()) {
            addresses.put(address.getAddress().getHostAddress());
        }
        addDefaultRoutes(link, item);
        if (Build.VERSION.SDK_INT >= 30) {
            Inet4Address server = link.getDhcpServerAddress();
            if (server != null) item.put("Server4", server.getHostAddress());
        }
        return item.put("Addresses", addresses);
    }

    private static void addDefaultRoutes(LinkProperties link, JSONObject item) throws JSONException {
        JSONArray gateways = new JSONArray();
        for (RouteInfo route : link.getRoutes()) {
            if (!route.isDefaultRoute()) continue;
            boolean v4 = route.getDestination().getAddress() instanceof Inet4Address;
            item.put(v4 ? "Default4" : "Default6", true);
            InetAddress gateway = route.getGateway();
            if (gateway != null && !gateway.isAnyLocalAddress()) {
                gateways.put(gateway.getHostAddress());
            }
        }
        item.put("Gateways", gateways);
    }
}
