package io.github.charg3d.perekat;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.app.admin.DevicePolicyManager;
import android.content.ComponentName;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Context;
import android.content.Intent;
import android.content.IntentFilter;
import android.content.pm.ServiceInfo;
import android.database.Cursor;
import android.net.Uri;
import android.provider.OpenableColumns;
import android.content.pm.ShortcutInfo;
import android.content.pm.ShortcutManager;
import android.content.res.Configuration;
import android.graphics.drawable.Icon;
import android.media.AudioAttributes;
import android.media.AudioManager;
import android.media.MediaPlayer;
import android.media.RingtoneManager;
import android.net.ConnectivityManager;
import android.net.LinkProperties;
import android.net.Network;
import android.net.NetworkRequest;
import android.net.wifi.WifiManager;
import android.os.BatteryManager;
import android.os.Build;
import android.os.Environment;
import android.os.Handler;
import android.os.IBinder;
import android.os.Looper;
import android.os.VibrationEffect;
import android.os.Vibrator;
import android.util.DisplayMetrics;
import android.util.Log;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.BufferedReader;
import java.io.File;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.net.HttpURLConnection;
import java.net.Inet4Address;
import java.net.InterfaceAddress;
import java.net.NetworkInterface;
import java.net.URLEncoder;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

/**
 * Keeps the daemon running. The daemon is the same program as on a computer,
 * started as a separate process; this service does for it what only an
 * Android application can: the clipboard, notifications, sounds, the battery.
 */
public class CoreService extends Service {
    private static final String TAG = "Perekat";
    private static final String CHANNEL_SERVICE = "service";
    private static final String CHANNEL_EVENTS = "events";
    static final String ACTION_SHARE = "io.github.charg3d.perekat.SHARE";
    private static final String ACTION_STOP_RING = "io.github.charg3d.perekat.STOP_RING";
    private static final String CHANNEL_FIND = "find";
    private static final int RING_NOTIFICATION = 2;

    /** Address of the interface, set once the daemon is up. */
    static volatile String url;
    /** Why the daemon could not start, if it could not. */
    static volatile String error;
    /** Guards the address below, so base and token always belong together. */
    private static final Object addressLock = new Object();
    private static volatile String base;
    private static volatile String token;

    private volatile Process daemon;
    private WifiManager.MulticastLock multicast;
    private volatile boolean running = true;
    private final Handler main = new Handler(Looper.getMainLooper());
    private final java.util.concurrent.atomic.AtomicInteger nextNotification =
            new java.util.concurrent.atomic.AtomicInteger(100);

    /** Records where the daemon listens. token comes before base, which says it is ready. */
    private static void setAddress(String address) {
        String one = address.substring(0, address.indexOf('#'));
        String key = address.substring(address.indexOf('#') + 1);
        synchronized (addressLock) {
            token = key;
            base = one;
            url = address;
        }
    }

    /** Forgets the address of a daemon that is gone. */
    private static void clearAddress() {
        synchronized (addressLock) {
            base = null;
            token = null;
            url = null;
        }
    }

    @Override
    public void onCreate() {
        super.onCreate();
        NotificationManager manager = getSystemService(NotificationManager.class);
        manager.createNotificationChannel(new NotificationChannel(
                CHANNEL_SERVICE, getString(R.string.channel_service), NotificationManager.IMPORTANCE_LOW));
        manager.createNotificationChannel(new NotificationChannel(
                CHANNEL_FIND, getString(R.string.channel_find), NotificationManager.IMPORTANCE_HIGH));
        manager.createNotificationChannel(new NotificationChannel(
                CHANNEL_EVENTS, getString(R.string.channel_events), NotificationManager.IMPORTANCE_DEFAULT));

        if (Build.VERSION.SDK_INT >= 34) {
            startForeground(1, statusNotification(null), ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE);
        } else {
            startForeground(1, statusNotification(null));
        }

        try {
            WifiManager wifi = (WifiManager) getApplicationContext().getSystemService(Context.WIFI_SERVICE);
            multicast = wifi.createMulticastLock("perekat");
            multicast.acquire();
        } catch (Exception e) {
            // Without it peers on the local network are not found by
            // broadcast, but the rest, such as the relay, still works.
            Log.w(TAG, "multicast", e);
        }

        new Thread(this::runDaemon, "daemon").start();
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        if (intent != null && ACTION_STOP_RING.equals(intent.getAction())) {
            main.post(this::stopRing);
        }
        if (intent != null && ACTION_SHARE.equals(intent.getAction())) {
            new Thread(() -> share(intent), "share").start();
        }
        return START_STICKY;
    }

    @Override
    public void onConfigurationChanged(Configuration configuration) {
        super.onConfigurationChanged(configuration);
        // The screen may have rotated: the daemon converts pixel touches with
        // the size, so it must hear about the new one.
        reportDisplay();
    }

    /** Sends what was shared from another application, showing how it goes. */
    private void share(Intent work) {
        String label = work.getStringExtra("label");
        String folder = work.getStringExtra("folder");
        String text = work.getStringExtra("text");
        List<Uri> files = work.getParcelableArrayListExtra("files");
        NotificationManager manager = getSystemService(NotificationManager.class);
        int id = nextNotification.getAndIncrement();
        Notification.Builder progress = new Notification.Builder(this, CHANNEL_SERVICE)
                .setSmallIcon(android.R.drawable.stat_sys_upload)
                .setContentTitle(getString(R.string.share_sending, label))
                .setOngoing(true)
                .setOnlyAlertOnce(true);
        String result;
        try {
            if (!waitReady(8000)) throw new Exception(getString(R.string.not_ready));
            String device = "?device=" + URLEncoder.encode(work.getStringExtra("device"), "UTF-8");
            if (files == null || files.isEmpty()) {
                call("POST", "text" + device, JSONObject.quote(text), 15000);
            } else {
                long total = 0;
                for (Uri file : files) total += Math.max(0, sizeOf(file));
                manager.notify(id, progress.setProgress(100, 0, total == 0).build());
                String path = folder == null ? "upload" + device : "fs/upload" + device + "&dir=" + URLEncoder.encode(folder, "UTF-8");
                upload(path, files, total, (sent, all) ->
                        manager.notify(id, progress.setProgress(100, (int) (sent * 100 / Math.max(1, all)), all == 0)
                                .setContentText(nameOf(files.get(0)) + (files.size() > 1 ? " +" + (files.size() - 1) : "")).build()));
            }
            result = getString(R.string.share_done, label);
        } catch (Exception e) {
            Log.w(TAG, "share", e);
            result = getString(R.string.share_failed, String.valueOf(e.getMessage()));
        }
        manager.notify(id, new Notification.Builder(this, CHANNEL_EVENTS)
                .setSmallIcon(android.R.drawable.stat_sys_upload_done)
                .setContentTitle(result)
                .setContentIntent(openApp())
                .setAutoCancel(true)
                .build());
    }

    private interface Progress {
        void at(long sent, long total);
    }

    /** Streams files to the daemon, which passes them on. */
    private void upload(String path, List<Uri> files, long total, Progress progress) throws Exception {
        String boundary = "perekat" + System.nanoTime();
        HttpURLConnection connection = open("POST", path);
        try {
            connection.setReadTimeout(0);
            connection.setDoOutput(true);
            connection.setChunkedStreamingMode(64 * 1024);
            connection.setRequestProperty("Content-Type", "multipart/form-data; boundary=" + boundary);
            try (OutputStream out = connection.getOutputStream()) {
                byte[] buffer = new byte[64 * 1024];
                long sent = 0;
                long shown = 0;
                for (Uri file : files) {
                    String name = nameOf(file).replace("\"", "'").replace("\r", "").replace("\n", "");
                    out.write(("--" + boundary + "\r\nContent-Disposition: form-data; name=\"file\"; filename=\"" + name
                            + "\"\r\nContent-Type: application/octet-stream\r\n\r\n").getBytes(StandardCharsets.UTF_8));
                    try (InputStream in = getContentResolver().openInputStream(file)) {
                        if (in == null) throw new Exception(name);
                        for (int n; (n = in.read(buffer)) > 0; ) {
                            out.write(buffer, 0, n);
                            sent += n;
                            if (System.currentTimeMillis() - shown > 500) {
                                shown = System.currentTimeMillis();
                                progress.at(sent, total);
                            }
                        }
                    }
                    out.write("\r\n".getBytes(StandardCharsets.UTF_8));
                }
                out.write(("--" + boundary + "--\r\n").getBytes(StandardCharsets.UTF_8));
            }
            if (connection.getResponseCode() != 200) throw new Exception(read(connection.getErrorStream()));
        } finally {
            connection.disconnect();
        }
    }

    private String nameOf(Uri file) {
        try (Cursor cursor = getContentResolver().query(file, new String[]{OpenableColumns.DISPLAY_NAME}, null, null, null)) {
            if (cursor != null && cursor.moveToFirst() && cursor.getString(0) != null) return cursor.getString(0);
        } catch (Exception ignored) {
            // Not every source tells the name.
        }
        String last = file.getLastPathSegment();
        return last == null ? "file" : last.substring(last.lastIndexOf('/') + 1);
    }

    private long sizeOf(Uri file) {
        try (Cursor cursor = getContentResolver().query(file, new String[]{OpenableColumns.SIZE}, null, null, null)) {
            if (cursor != null && cursor.moveToFirst() && !cursor.isNull(0)) return cursor.getLong(0);
        } catch (Exception ignored) {
            // Not every source tells the size.
        }
        return 0;
    }

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }

    @Override
    public void onDestroy() {
        running = false;
        if (daemon != null) daemon.destroy();
        stopRing();
        if (multicast != null && multicast.isHeld()) multicast.release();
        try {
            getSystemService(ConnectivityManager.class).unregisterNetworkCallback(networks);
        } catch (Exception ignored) {
            // It was never registered: the daemon did not start.
        }
        clearAddress();
        super.onDestroy();
    }

    private PendingIntent openApp() {
        return PendingIntent.getActivity(this, 0, new Intent(this, MainActivity.class), PendingIntent.FLAG_IMMUTABLE);
    }

    /** Received files go to the shared Download folder when the user allowed it. */
    private File downloads() {
        if (Build.VERSION.SDK_INT >= 30 && Environment.isExternalStorageManager()) {
            return Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOWNLOADS);
        }
        return getExternalFilesDir(Environment.DIRECTORY_DOWNLOADS);
    }

    private void runDaemon() {
        try {
            File program = new File(getApplicationInfo().nativeLibraryDir, "libperekat.so");
            ProcessBuilder builder = new ProcessBuilder(
                    program.getAbsolutePath(), "phone",
                    "-dir", getFilesDir().getAbsolutePath(),
                    "-downloads", downloads().getAbsolutePath(),
                    "-name", Build.MODEL,
                    "-nets", String.join(",", addresses()));
            builder.environment().put("HOME", Environment.getExternalStorageDirectory().getAbsolutePath());
            builder.environment().put("TMPDIR", getCacheDir().getAbsolutePath());
            // The daemon decides at start whether it can replay touches.
            builder.environment().put("PEREKAT_ACCESSIBILITY", PerekatAccessibilityService.isEnabled(this) ? "1" : "0");
            daemon = builder.start();

            new Thread(() -> copyToLog(daemon.getErrorStream()), "daemon-log").start();
            BufferedReader out = new BufferedReader(new InputStreamReader(daemon.getInputStream(), StandardCharsets.UTF_8));
            String address = out.readLine();
            if (address == null || !address.contains("/#")) {
                error = "the daemon did not start";
                daemon.destroy();
                return;
            }
            error = null;
            setAddress(address);
            reportDisplay();

            new Thread(this::serveDaemon, "host").start();
            new Thread(this::reportBattery, "battery").start();
            new Thread(this::publishDevices, "shortcuts").start();
            new Thread(this::reportState, "state").start();
            getSystemService(ConnectivityManager.class).registerNetworkCallback(
                    new NetworkRequest.Builder().build(), networks);
            int code = daemon.waitFor();
            // A dead daemon must not look alive to the page or to waitReady.
            clearAddress();
            if (running) error = "the daemon stopped (code " + code + ")";
        } catch (Exception e) {
            Log.e(TAG, "daemon", e);
            error = String.valueOf(e.getMessage());
        }
    }

    /**
     * The phone's IPv4 addresses as "address/prefix length". The daemon cannot
     * list them itself: Android keeps that from programs. Networks without
     * broadcast, such as a VPN, are given a prefix of 32.
     */
    private static List<String> addresses() {
        List<String> list = new ArrayList<>();
        try {
            for (NetworkInterface network : Collections.list(NetworkInterface.getNetworkInterfaces())) {
                if (!network.isUp() || network.isLoopback()) continue;
                for (InterfaceAddress address : network.getInterfaceAddresses()) {
                    if (!(address.getAddress() instanceof Inet4Address)) continue;
                    int prefix = address.getBroadcast() == null ? 32 : address.getNetworkPrefixLength();
                    list.add(address.getAddress().getHostAddress() + "/" + prefix);
                }
            }
        } catch (Exception e) {
            Log.w(TAG, "addresses", e);
        }
        return list;
    }

    /** Tells the daemon whenever the phone joins or leaves a network. */
    private final ConnectivityManager.NetworkCallback networks = new ConnectivityManager.NetworkCallback() {
        @Override
        public void onAvailable(Network network) {
            report();
        }

        @Override
        public void onLost(Network network) {
            report();
        }

        @Override
        public void onLinkPropertiesChanged(Network network, LinkProperties properties) {
            report();
        }

        private void report() {
            // Addresses settle a moment after the network changes.
            main.postDelayed(() -> new Thread(() -> {
                try {
                    call("POST", "host/network", new JSONArray(addresses()).toString(), 5000);
                } catch (Exception ignored) {
                    // The daemon is not up; it gets the addresses when it starts.
                }
            }).start(), 500);
        }
    };

    private void copyToLog(InputStream stream) {
        try (BufferedReader reader = new BufferedReader(new InputStreamReader(stream, StandardCharsets.UTF_8))) {
            for (String line; (line = reader.readLine()) != null; ) Log.i(TAG, line);
        } catch (Exception ignored) {
            // The daemon is gone.
        }
    }

    /** Asks the daemon, over and over, what it needs done. */
    private void serveDaemon() {
        while (running) {
            try {
                String answer = call("GET", "host/next", null, 40_000);
                if (answer.isEmpty()) continue;
                JSONObject event = new JSONObject(answer);
                switch (event.optString("type")) {
                    case "clipboard":
                        String text = event.optString("text");
                        main.post(() -> getSystemService(ClipboardManager.class)
                                .setPrimaryClip(ClipData.newPlainText("Перекат", text)));
                        break;
                    case "notify":
                        getSystemService(NotificationManager.class).notify(nextNotification.getAndIncrement(),
                                new Notification.Builder(this, CHANNEL_EVENTS)
                                        .setSmallIcon(android.R.drawable.stat_notify_sync_noanim)
                                        .setContentTitle(event.optString("title"))
                                        .setContentText(event.optString("body"))
                                        .setContentIntent(openApp())
                                        .setAutoCancel(true)
                                        .build());
                        break;
                    case "ring":
                        main.post(this::ring);
                        break;
                    case "lock":
                        DevicePolicyManager policy = getSystemService(DevicePolicyManager.class);
                        if (policy.isAdminActive(new ComponentName(this, LockAdmin.class))) policy.lockNow();
                        else tell(getString(R.string.lock_denied));
                        break;
                    case "reply":
                        if (!NotifyRelay.reply(event.optString("key"), event.optString("text"))) tell(getString(R.string.reply_failed));
                        break;
                    case "screen":
                        new Thread(() -> ScreenCapture.capture(this), "screen").start();
                        break;
                    case "ui":
                        new Thread(this::dumpTree, "ui").start();
                        break;
                    case "gesture":
                        if (!PerekatAccessibilityService.handle(event.optJSONObject("gesture"))) {
                            Log.w(TAG, "gesture not performed");
                        }
                        break;
                }
            } catch (Exception e) {
                sleep(1000);
            }
        }
    }

    /** Reads the accessibility tree of the screen in front and sends it. */
    private void dumpTree() {
        JSONObject tree = PerekatAccessibilityService.tree();
        if (tree == null) {
            postHost("host/ui", null, getString(R.string.accessibility_off));
            return;
        }
        postHost("host/ui", tree.toString().getBytes(StandardCharsets.UTF_8), null);
    }

    /**
     * Keeps the status notification in step with what the daemon announces:
     * the features of perekat.caps and the health of every link.
     */
    private void reportState() {
        String shown = null;
        while (running) {
            try {
                JSONObject state = new JSONObject(call("GET", "host/state", null, 5000));
                String text = describe(state);
                if (!text.equals(shown)) {
                    shown = text;
                    getSystemService(NotificationManager.class).notify(1, statusNotification(text));
                }
            } catch (Exception ignored) {
                // The daemon is not up yet; try again in a moment.
            }
            sleep(15_000);
        }
    }

    /** One line about the features and links in the daemon's state. */
    private String describe(JSONObject state) {
        int online = 0;
        boolean relay = false;
        long rtt = -1;
        JSONArray devices = state.optJSONArray("devices");
        if (devices != null) {
            for (int i = 0; i < devices.length(); i++) {
                JSONObject device = devices.optJSONObject(i);
                JSONObject health = device == null ? null : device.optJSONObject("health");
                String transport = health == null ? "offline" : health.optString("transport", "offline");
                if ("offline".equals(transport)) continue;
                online++;
                if ("relay".equals(transport)) relay = true;
                long ms = health.optLong("rttMs", -1);
                if (ms >= 0 && (rtt < 0 || ms < rtt)) rtt = ms;
            }
        }
        JSONObject caps = state.optJSONObject("caps");
        int features = caps == null ? 0 : caps.length();
        String links = online == 0 ? getString(R.string.status_offline)
                : relay ? getString(R.string.status_relay) : getString(R.string.status_lan);
        String text = getString(R.string.status_line, online, features) + " · " + links;
        if (rtt >= 0) text += " " + getString(R.string.status_rtt, rtt);
        return text;
    }

    /** The ongoing notification, with an optional status line. */
    private Notification statusNotification(String text) {
        Notification.Builder builder = new Notification.Builder(this, CHANNEL_SERVICE)
                .setSmallIcon(android.R.drawable.stat_notify_sync_noanim)
                .setContentTitle(getString(R.string.running))
                .setContentIntent(openApp())
                .setOngoing(true);
        if (text != null) builder.setContentText(text);
        return builder.build();
    }

    /**
     * Android 14 wants the media projection foreground service type running
     * before a projection is taken.
     */
    void promoteProjection() {
        if (Build.VERSION.SDK_INT < 34) return;
        CountDownLatch done = new CountDownLatch(1);
        main.post(() -> {
            try {
                startForeground(1, statusNotification(getString(R.string.screen_capturing)),
                        ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE | ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION);
            } finally {
                done.countDown();
            }
        });
        try {
            done.await(5, TimeUnit.SECONDS);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
    }

    /** Sends a picture or tree, or why there is none, to a host bridge path. */
    static void postHost(String path, byte[] data, String error) {
        try {
            if (error != null) path += "?error=" + URLEncoder.encode(error, "UTF-8");
            HttpURLConnection connection = open("POST", path);
            connection.setReadTimeout(10_000);
            if (data != null) {
                connection.setDoOutput(true);
                connection.setFixedLengthStreamingMode(data.length);
                try (OutputStream out = connection.getOutputStream()) {
                    out.write(data);
                }
            }
            connection.getResponseCode();
            connection.disconnect();
        } catch (Exception e) {
            Log.w(TAG, "post " + path, e);
        }
    }

    /** Shows a short note about something that could not be done. */
    private void tell(String text) {
        getSystemService(NotificationManager.class).notify(nextNotification.getAndIncrement(),
                new Notification.Builder(this, CHANNEL_EVENTS)
                        .setSmallIcon(android.R.drawable.stat_notify_sync_noanim)
                        .setContentTitle(getString(R.string.app_name))
                        .setContentText(text)
                        .setStyle(new Notification.BigTextStyle().bigText(text))
                        .setContentIntent(openApp())
                        .setAutoCancel(true)
                        .build());
    }

    private MediaPlayer ringing;
    private int alarmVolume = -1;

    /**
     * Makes the phone heard so that it can be found: the alarm sound at full
     * volume, which a silenced phone plays too, and vibration. It stops by
     * itself, or when its notification is touched.
     */
    private void ring() {
        stopRing();
        try {
            AudioManager audio = getSystemService(AudioManager.class);
            alarmVolume = audio.getStreamVolume(AudioManager.STREAM_ALARM);
            audio.setStreamVolume(AudioManager.STREAM_ALARM, audio.getStreamMaxVolume(AudioManager.STREAM_ALARM), 0);
            Uri sound = RingtoneManager.getDefaultUri(RingtoneManager.TYPE_ALARM);
            if (sound == null) sound = RingtoneManager.getDefaultUri(RingtoneManager.TYPE_RINGTONE);
            MediaPlayer player = new MediaPlayer();
            player.setAudioAttributes(new AudioAttributes.Builder()
                    .setUsage(AudioAttributes.USAGE_ALARM)
                    .setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION)
                    .build());
            player.setDataSource(this, sound);
            player.setLooping(true);
            player.prepare();
            player.start();
            ringing = player;
        } catch (Exception e) {
            Log.w(TAG, "ring", e);
        }
        try {
            getSystemService(Vibrator.class).vibrate(VibrationEffect.createWaveform(new long[]{0, 700, 500}, 0));
        } catch (Exception e) {
            Log.w(TAG, "vibrate", e);
        }
        PendingIntent stop = PendingIntent.getService(this, 1,
                new Intent(this, CoreService.class).setAction(ACTION_STOP_RING), PendingIntent.FLAG_IMMUTABLE);
        getSystemService(NotificationManager.class).notify(RING_NOTIFICATION,
                new Notification.Builder(this, CHANNEL_FIND)
                        .setSmallIcon(android.R.drawable.ic_lock_idle_alarm)
                        .setContentTitle(getString(R.string.ring_title))
                        .setContentText(getString(R.string.ring_text))
                        .setContentIntent(stop)
                        .setDeleteIntent(stop)
                        .setCategory(Notification.CATEGORY_ALARM)
                        .setAutoCancel(true)
                        .build());
        main.removeCallbacks(stopRinging);
        main.postDelayed(stopRinging, 30_000);
    }

    private final Runnable stopRinging = this::stopRing;

    private void stopRing() {
        main.removeCallbacks(stopRinging);
        if (ringing != null) {
            try {
                ringing.stop();
                ringing.release();
            } catch (Exception ignored) {
                // It had stopped already.
            }
            ringing = null;
        }
        if (alarmVolume >= 0) {
            getSystemService(AudioManager.class).setStreamVolume(AudioManager.STREAM_ALARM, alarmVolume, 0);
            alarmVolume = -1;
        }
        try {
            getSystemService(Vibrator.class).cancel();
        } catch (Exception ignored) {
            // No vibrator.
        }
        getSystemService(NotificationManager.class).cancel(RING_NOTIFICATION);
    }

    /**
     * Tells the daemon the display size in pixels. input.v1 sends touches in
     * pixels while the accessibility service places them in fractions of the
     * display, so the daemon needs the size to convert one into the other.
     */
    private void reportDisplay() {
        DisplayMetrics metrics = getResources().getDisplayMetrics();
        JSONObject size = new JSONObject();
        try {
            size.put("width", metrics.widthPixels);
            size.put("height", metrics.heightPixels);
        } catch (Exception ignored) {
            return;
        }
        new Thread(() -> {
            try {
                call("POST", "host/display", size.toString(), 5000);
            } catch (Exception ignored) {
                // The daemon is not up; it asks again when it is.
            }
        }, "display").start();
    }

    private void reportBattery() {
        while (running) {
            try {
                Intent state = registerReceiver(null, new IntentFilter(Intent.ACTION_BATTERY_CHANGED));
                if (state != null) {
                    int level = state.getIntExtra(BatteryManager.EXTRA_LEVEL, -1);
                    int scale = state.getIntExtra(BatteryManager.EXTRA_SCALE, 100);
                    int status = state.getIntExtra(BatteryManager.EXTRA_STATUS, -1);
                    boolean charging = status == BatteryManager.BATTERY_STATUS_CHARGING
                            || status == BatteryManager.BATTERY_STATUS_FULL;
                    JSONObject body = new JSONObject();
                    body.put("charge", level < 0 ? -1 : level * 100 / scale);
                    body.put("charging", charging);
                    call("POST", "host/battery", body.toString(), 5000);
                }
            } catch (Exception ignored) {
                // Tried again in a minute.
            }
            sleep(60_000);
        }
    }

    /**
     * Keeps the paired devices published as sharing shortcuts, so the system
     * offers them by name in its share sheet.
     */
    private void publishDevices() {
        String published = null;
        while (running) {
            try {
                JSONArray devices = new JSONArray(call("GET", "devices", null, 5000));
                List<ShortcutInfo> shortcuts = new ArrayList<>();
                StringBuilder now = new StringBuilder();
                for (int i = 0; i < devices.length() && shortcuts.size() < 4; i++) {
                    JSONObject d = devices.getJSONObject(i);
                    if (!d.optBoolean("paired") || d.optBoolean("foreign")) continue;
                    String id = d.getString("id");
                    String name = d.getString("name");
                    now.append(id).append('=').append(name).append(';');
                    shortcuts.add(new ShortcutInfo.Builder(this, ShareActivity.SHORTCUT_PREFIX + id)
                            .setShortLabel(name)
                            .setIcon(Icon.createWithResource(this,
                                    "phone".equals(d.optString("type")) ? R.drawable.ic_phone : R.drawable.ic_computer))
                            .setIntent(new Intent(this, ShareActivity.class).setAction(Intent.ACTION_SEND))
                            .setCategories(Collections.singleton("io.github.charg3d.perekat.category.DEVICE"))
                            .setLongLived(true)
                            .setRank(shortcuts.size())
                            .build());
                }
                if (!now.toString().equals(published)) {
                    getSystemService(ShortcutManager.class).setDynamicShortcuts(shortcuts);
                    published = now.toString();
                }
            } catch (Exception e) {
                Log.w(TAG, "shortcuts", e);
            }
            sleep(20_000);
        }
    }

    /** Tells the daemon what the user copied. */
    static void clipboardChanged(String text) {
        if (base == null || text == null || text.isEmpty()) return;
        new Thread(() -> {
            try {
                call("POST", "host/clipboard", JSONObject.quote(text), 5000);
            } catch (Exception ignored) {
                // The daemon is not up; the next copy will get through.
            }
        }).start();
    }

    /** Waits for the daemon to come up; false if it does not in time. */
    static boolean waitReady(long millis) {
        for (long waited = 0; base == null && error == null && waited < millis; waited += 100) sleep(100);
        return base != null;
    }

    /** Starts a call to the daemon's local API. */
    static HttpURLConnection open(String method, String path) throws Exception {
        // Read the pair together: a restart changes the token, and half of
        // an old address would be refused.
        String address, key;
        synchronized (addressLock) {
            address = base;
            key = token;
        }
        if (address == null || key == null) throw new Exception("the daemon is not running");
        HttpURLConnection connection = (HttpURLConnection) new URL(address + "api/" + path).openConnection();
        connection.setRequestMethod(method);
        connection.setRequestProperty("X-Perekat-Token", key);
        connection.setConnectTimeout(5000);
        return connection;
    }

    static String read(InputStream stream) throws Exception {
        StringBuilder text = new StringBuilder();
        if (stream == null) return "";
        try (BufferedReader reader = new BufferedReader(new InputStreamReader(stream, StandardCharsets.UTF_8))) {
            for (String line; (line = reader.readLine()) != null; ) text.append(line);
        }
        return text.toString();
    }

    static String call(String method, String path, String body, int timeout) throws Exception {
        HttpURLConnection connection = open(method, path);
        try {
            connection.setReadTimeout(timeout);
            if (body != null) {
                connection.setDoOutput(true);
                try (OutputStream out = connection.getOutputStream()) {
                    out.write(body.getBytes(StandardCharsets.UTF_8));
                }
            }
            if (connection.getResponseCode() != 200) throw new Exception(read(connection.getErrorStream()));
            return read(connection.getInputStream());
        } finally {
            connection.disconnect();
        }
    }

    private static void sleep(long millis) {
        try {
            Thread.sleep(millis);
        } catch (InterruptedException ignored) {
            Thread.currentThread().interrupt();
        }
    }
}
