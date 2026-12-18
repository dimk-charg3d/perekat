package io.github.charg3d.perekat;

import android.accessibilityservice.AccessibilityService;
import android.accessibilityservice.GestureDescription;
import android.content.ComponentName;
import android.content.Context;
import android.graphics.Path;
import android.graphics.Rect;
import android.os.Bundle;
import android.provider.Settings;
import android.util.DisplayMetrics;
import android.view.accessibility.AccessibilityEvent;
import android.view.accessibility.AccessibilityNodeInfo;

import org.json.JSONArray;
import org.json.JSONObject;

/**
 * Replays touches and keys sent by another device, and describes the screen
 * in front as a compact tree. It does nothing on its own: no gestures are
 * dispatched and no tree is read unless the daemon asks.
 */
public class PerekatAccessibilityService extends AccessibilityService {
    /** Nodes are capped so one huge screen cannot flood the answer. */
    private static final int MAX_NODES = 2000;
    private static final int MAX_DEPTH = 60;
    private static final int MAX_TEXT = 200;

    private static volatile PerekatAccessibilityService running;

    /** The connected service, or null when it is off. */
    static PerekatAccessibilityService running() {
        return running;
    }

    /** Whether the user turned the service on in the system's settings. */
    static boolean isEnabled(Context context) {
        String enabled = Settings.Secure.getString(context.getContentResolver(),
                Settings.Secure.ENABLED_ACCESSIBILITY_SERVICES);
        if (enabled == null) return false;
        ComponentName me = new ComponentName(context, PerekatAccessibilityService.class);
        for (String item : enabled.split(":")) {
            ComponentName name = ComponentName.unflattenFromString(item);
            if (me.equals(name)) return true;
        }
        return false;
    }

    @Override
    protected void onServiceConnected() {
        super.onServiceConnected();
        running = this;
        report(true);
    }

    @Override
    public boolean onUnbind(android.content.Intent intent) {
        running = null;
        report(false);
        return super.onUnbind(intent);
    }

    @Override
    public void onDestroy() {
        running = null;
        report(false);
        super.onDestroy();
    }

    @Override
    public void onAccessibilityEvent(AccessibilityEvent event) {
        // Windows change all the time; the tree is read only on request.
    }

    @Override
    public void onInterrupt() {
        // Nothing runs long enough to interrupt.
    }

    /** Tells the daemon whether touches can be replayed now. */
    private void report(boolean active) {
        new Thread(() -> {
            try {
                JSONObject state = new JSONObject().put("active", active);
                CoreService.call("POST", "host/accessibility", state.toString(), 5000);
            } catch (Exception ignored) {
                // The daemon is not up; it asks again when it is.
            }
        }, "accessibility-report").start();
    }

    /** Runs one gesture the daemon sent; false if it could not. */
    static boolean handle(JSONObject gesture) {
        PerekatAccessibilityService service = running;
        if (service == null || gesture == null) return false;
        return service.perform(gesture);
    }

    private boolean perform(JSONObject gesture) {
        DisplayMetrics metrics = getResources().getDisplayMetrics();
        int width = metrics.widthPixels;
        int height = metrics.heightPixels;
        switch (gesture.optString("kind")) {
            case "tap":
                return tap(clamp((float) (gesture.optDouble("x") * width), width),
                        clamp((float) (gesture.optDouble("y") * height), height),
                        gesture.optInt("duration", 40));
            case "swipe":
                return swipe(clamp((float) (gesture.optDouble("x") * width), width),
                        clamp((float) (gesture.optDouble("y") * height), height),
                        clamp((float) (gesture.optDouble("x2") * width), width),
                        clamp((float) (gesture.optDouble("y2") * height), height),
                        gesture.optInt("duration", 250));
            case "text":
                return type(gesture.optString("text"));
            case "back":
                return performGlobalAction(GLOBAL_ACTION_BACK);
            case "home":
                return performGlobalAction(GLOBAL_ACTION_HOME);
            case "recents":
                return performGlobalAction(GLOBAL_ACTION_RECENTS);
            default:
                return false;
        }
    }

    private boolean tap(float x, float y, int duration) {
        Path path = new Path();
        path.moveTo(x, y);
        return dispatch(path, Math.max(1, duration));
    }

    private boolean swipe(float x1, float y1, float x2, float y2, int duration) {
        Path path = new Path();
        path.moveTo(x1, y1);
        path.lineTo(x2, y2);
        return dispatch(path, Math.max(1, duration));
    }

    /** Keeps a point on the screen: a gesture outside it does nothing. */
    private static float clamp(float value, int size) {
        return Math.max(0, Math.min(value, size - 1));
    }

    private boolean dispatch(Path path, long duration) {
        GestureDescription stroke = new GestureDescription.Builder()
                .addStroke(new GestureDescription.StrokeDescription(path, 0, Math.min(duration, 60_000)))
                .build();
        return dispatchGesture(stroke, null, null);
    }

    /** Types into the focused field. */
    private boolean type(String text) {
        AccessibilityNodeInfo focus = findFocus(AccessibilityNodeInfo.FOCUS_INPUT);
        if (focus == null) return false;
        try {
            Bundle args = new Bundle();
            args.putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, text);
            return focus.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT, args);
        } finally {
            focus.recycle();
        }
    }

    /** The screen in front as compact JSON, or null when nothing is shown. */
    static JSONObject tree() {
        PerekatAccessibilityService service = running;
        if (service == null) return null;
        AccessibilityNodeInfo root = service.getRootInActiveWindow();
        if (root == null) return null;
        try {
            int[] count = {0};
            JSONObject out = node(root, 0, count);
            out.put("package", String.valueOf(root.getPackageName()));
            return out;
        } catch (Exception e) {
            return null;
        } finally {
            // The tree holds copies of the framework's nodes; each one is
            // returned to the pool when it is no longer needed.
            root.recycle();
        }
    }

    private static JSONObject node(AccessibilityNodeInfo info, int depth, int[] count) throws Exception {
        count[0]++;
        JSONObject out = new JSONObject();
        String text = trim(info.getText());
        if (!text.isEmpty()) out.put("text", text);
        String desc = trim(info.getContentDescription());
        if (!desc.isEmpty()) out.put("desc", desc);
        String id = info.getViewIdResourceName();
        if (id != null && !id.isEmpty()) out.put("id", id);
        CharSequence cls = info.getClassName();
        if (cls != null) {
            String name = cls.toString();
            out.put("class", name.substring(name.lastIndexOf('.') + 1));
        }
        Rect bounds = new Rect();
        info.getBoundsInScreen(bounds);
        out.put("bounds", new JSONArray().put(bounds.left).put(bounds.top).put(bounds.right).put(bounds.bottom));
        if (info.isClickable()) out.put("clickable", true);
        if (info.isEditable()) out.put("editable", true);
        if (info.isScrollable()) out.put("scrollable", true);
        if (info.isFocused()) out.put("focused", true);
        if (info.isCheckable()) out.put("checked", info.isChecked());
        if (depth < MAX_DEPTH && count[0] < MAX_NODES) {
            JSONArray children = new JSONArray();
            for (int i = 0; i < info.getChildCount() && count[0] < MAX_NODES; i++) {
                AccessibilityNodeInfo child = info.getChild(i);
                if (child == null) continue;
                try {
                    children.put(node(child, depth + 1, count));
                } finally {
                    child.recycle();
                }
            }
            if (children.length() > 0) out.put("children", children);
        }
        return out;
    }

    private static String trim(CharSequence text) {
        if (text == null) return "";
        String value = text.toString().trim();
        return value.length() > MAX_TEXT ? value.substring(0, MAX_TEXT) : value;
    }
}
