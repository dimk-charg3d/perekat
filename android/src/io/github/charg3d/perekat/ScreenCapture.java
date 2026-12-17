package io.github.charg3d.perekat;

import android.app.Activity;
import android.content.Context;
import android.content.Intent;
import android.graphics.Bitmap;
import android.graphics.PixelFormat;
import android.hardware.display.DisplayManager;
import android.hardware.display.VirtualDisplay;
import android.media.Image;
import android.media.ImageReader;
import android.media.projection.MediaProjection;
import android.media.projection.MediaProjectionManager;
import android.os.Handler;
import android.os.HandlerThread;
import android.os.Looper;
import android.os.SystemClock;
import android.util.DisplayMetrics;
import android.util.Log;

import java.io.ByteArrayOutputStream;
import java.nio.ByteBuffer;

/**
 * Takes single frames of the screen with MediaProjection, only when the daemon
 * asks for one. The projection itself is kept after the user allows it once,
 * but the virtual display lives for a single frame, so nothing records in the
 * background and the battery is not drained.
 */
final class ScreenCapture {
    private static final String TAG = "Perekat";

    private static final Object lock = new Object();
    private static MediaProjection projection;
    private static Intent consentData;
    private static boolean asking;

    private ScreenCapture() {}

    /** Receives the answer of the system's consent dialog. */
    static void onConsent(int result, Intent data) {
        synchronized (lock) {
            consentData = result == Activity.RESULT_OK ? data : null;
            asking = false;
            lock.notifyAll();
        }
    }

    /** Whether the user already allowed capture in this process. */
    static boolean hasConsent() {
        synchronized (lock) {
            return projection != null || consentData != null;
        }
    }

    /**
     * Waits for the user's one-time consent, opening the dialog if needed.
     * The dialog is an activity because Android only asks from one.
     */
    private static Intent consent(Context context, long millis) {
        synchronized (lock) {
            if (consentData != null) return consentData;
            if (!asking) {
                asking = true;
                context.startActivity(new Intent(context, ScreenPermissionActivity.class)
                        .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK));
            }
            long end = SystemClock.uptimeMillis() + millis;
            while (asking) {
                long left = end - SystemClock.uptimeMillis();
                if (left <= 0) break;
                try {
                    lock.wait(left);
                } catch (InterruptedException e) {
                    Thread.currentThread().interrupt();
                    break;
                }
            }
            return consentData;
        }
    }

    /** Returns the projection, asking for consent the first time. */
    private static MediaProjection projection(Context context) throws Exception {
        synchronized (lock) {
            if (projection != null) return projection;
        }
        Intent data = consent(context, 12_000);
        if (data == null) throw new Exception(context.getString(R.string.screen_denied));
        // Android 14 wants the media projection type running before the
        // projection is taken.
        if (context instanceof CoreService) ((CoreService) context).promoteProjection();
        MediaProjectionManager manager = (MediaProjectionManager) context.getSystemService(Context.MEDIA_PROJECTION_SERVICE);
        MediaProjection made = manager.getMediaProjection(Activity.RESULT_OK, data);
        if (made == null) throw new Exception(context.getString(R.string.screen_denied));
        made.registerCallback(new MediaProjection.Callback() {
            @Override
            public void onStop() {
                synchronized (lock) {
                    projection = null;
                    consentData = null;
                }
            }
        }, new Handler(Looper.getMainLooper()));
        synchronized (lock) {
            projection = made;
        }
        return made;
    }

    /** Captures one frame and sends it to the daemon as JPEG. */
    static void capture(Context context) {
        try {
            MediaProjection projection = projection(context);
            DisplayMetrics metrics = context.getResources().getDisplayMetrics();
            int width = metrics.widthPixels;
            int height = metrics.heightPixels;
            int density = metrics.densityDpi;

            ImageReader reader = ImageReader.newInstance(width, height, PixelFormat.RGBA_8888, 2);
            HandlerThread thread = new HandlerThread("capture");
            thread.start();
            Handler handler = new Handler(thread.getLooper());
            final VirtualDisplay[] display = new VirtualDisplay[1];
            reader.setOnImageAvailableListener(new ImageReader.OnImageAvailableListener() {
                @Override
                public void onImageAvailable(ImageReader source) {
                    byte[] jpeg = null;
                    String error = null;
                    try (Image image = source.acquireLatestImage()) {
                        if (image == null) {
                            error = context.getString(R.string.screen_empty);
                        } else {
                            jpeg = toJPEG(image, width, height);
                        }
                    } catch (Exception e) {
                        Log.w(TAG, "capture frame", e);
                        error = String.valueOf(e.getMessage());
                    }
                    source.close();
                    if (display[0] != null) {
                        display[0].release();
                        display[0] = null;
                    }
                    thread.quitSafely();
                    if (jpeg != null) post("host/screen", jpeg, null);
                    else post("host/screen", null, error == null ? context.getString(R.string.screen_empty) : error);
                }
            }, handler);
            try {
                display[0] = projection.createVirtualDisplay("perekat", width, height, density,
                        DisplayManager.VIRTUAL_DISPLAY_FLAG_AUTO_MIRROR, reader.getSurface(), null, handler);
            } catch (Exception e) {
                reader.close();
                thread.quitSafely();
                throw e;
            }
            // A display that never produces a frame must not hold the reader
            // and its thread forever.
            handler.postDelayed(() -> {
                if (display[0] == null) return;
                display[0].release();
                display[0] = null;
                reader.close();
                thread.quitSafely();
            }, 10_000);
        } catch (Exception e) {
            Log.w(TAG, "capture", e);
            post("host/screen", null, String.valueOf(e.getMessage()));
        }
    }

    /** Turns the RGBA frame into a JPEG, dropping the row padding. */
    private static byte[] toJPEG(Image image, int width, int height) {
        Image.Plane plane = image.getPlanes()[0];
        ByteBuffer buffer = plane.getBuffer();
        int pixelStride = plane.getPixelStride();
        int rowStride = plane.getRowStride();
        int rowPadding = rowStride - pixelStride * width;
        Bitmap padded = Bitmap.createBitmap(width + rowPadding / pixelStride, height, Bitmap.Config.ARGB_8888);
        padded.copyPixelsFromBuffer(buffer);
        Bitmap frame = Bitmap.createBitmap(padded, 0, 0, width, height);
        if (frame != padded) padded.recycle();
        ByteArrayOutputStream out = new ByteArrayOutputStream();
        frame.compress(Bitmap.CompressFormat.JPEG, 80, out);
        frame.recycle();
        return out.toByteArray();
    }

    /** Sends a frame, or why there is none, to the daemon's host bridge. */
    static void post(String path, byte[] data, String error) {
        CoreService.postHost(path, data, error);
    }
}
