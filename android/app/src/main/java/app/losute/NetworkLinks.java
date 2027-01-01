package app.losute;

import android.content.Context;
import android.net.ConnectivityManager;
import android.net.LinkAddress;
import android.net.LinkProperties;
import android.net.Network;
import android.net.NetworkCapabilities;
import android.net.RouteInfo;
import android.os.Build;

import org.json.JSONArray;
import org.json.JSONException;
import org.json.JSONObject;

import java.net.Inet4Address;
import java.net.InetAddress;
import java.net.InterfaceAddress;
import java.net.NetworkInterface;
import java.net.SocketException;
import java.util.Enumeration;
import java.util.TreeSet;

/** Read the OS view on a worker thread. Never open a socket or change network preference. */
final class NetworkLinks {
    private NetworkLinks() {}

    static String read(Context context) {
        if (context == null) return null;
        ConnectivityManager manager = context.getSystemService(ConnectivityManager.class);
        if (manager == null) return null;
        try {
            Network active = manager.getActiveNetwork();
            LinkProperties link = active == null ? null : manager.getLinkProperties(active);
            NetworkCapabilities caps = active == null ? null : manager.getNetworkCapabilities(active);
            JSONArray links = new JSONArray();
            if (link != null) links.put(describe(link));
            JSONArray lan = localSubnets(link, caps);
            if (link == null && lan.length() == 0) return null;
            return new JSONObject().put("RoutesKnown", link != null).put("Links", links)
                    .put("LAN", lan).toString();
        } catch (SecurityException | JSONException unavailable) {
            return null;
        }
    }

    // The hotspot can serve a computer while the default route uses cellular.
    // Keep these local-only prefixes out of ICE and gateway selection.
    private static JSONArray localSubnets(LinkProperties link, NetworkCapabilities caps) {
        TreeSet<String> addresses = new TreeSet<>();
        if (link != null && caps != null && (caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI)
                || caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET))) {
            for (LinkAddress addr : link.getLinkAddresses()) {
                addSubnet(addresses, addr.getAddress(), addr.getPrefixLength());
            }
        }
        try {
            Enumeration<NetworkInterface> interfaces = NetworkInterface.getNetworkInterfaces();
            while (interfaces != null && interfaces.hasMoreElements()) {
                NetworkInterface nic = interfaces.nextElement();
                if (link != null && nic.getName().equals(link.getInterfaceName())) continue;
                if (!nic.isUp() || nic.isLoopback() || nic.isPointToPoint()) continue;
                for (InterfaceAddress addr : nic.getInterfaceAddresses()) {
                    if (addr.getBroadcast() != null && addr.getAddress().isSiteLocalAddress()) {
                        addSubnet(addresses, addr.getAddress(), addr.getNetworkPrefixLength());
                    }
                }
            }
        } catch (SocketException | SecurityException unavailable) {
            // Some devices only allow access to the active LinkProperties.
        }
        return new JSONArray(addresses);
    }

    private static void addSubnet(TreeSet<String> addresses, InetAddress ip, int bits) {
        if (ip instanceof Inet4Address && bits > 0 && bits < 32) {
            addresses.add(ip.getHostAddress() + "/" + bits);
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
