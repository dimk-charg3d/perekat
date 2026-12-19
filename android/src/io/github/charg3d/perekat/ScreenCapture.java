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
import android.os.Build;
import android.os.Handler;
import android.os.HandlerThread;
import android.os.Looper;
import android.os.SystemClock;
import android.util.DisplayMetrics;
import android.util.Log;

import java.io.ByteArrayOutputStream;
import java.nio.ByteBuffer;
import java.util.concurrent.atomic.AtomicBoolean;

/**
 * Takes single frames of the screen with MediaProjection, only when the daemon
 * asks for one. From Android 14 a projection may be used for one capture
 * session only, so every frame asks again there; older versions keep the
 * projection once the user allowed it. Either way the virtual display lives
 * for a single frame, so nothing records in the background.
 */
final class ScreenCapture {
    private static final String TAG = "Perekat";

    private static final Object lock = new Object();
    private static MediaProjection projection;
    private static Intent consentData;
    private static boolean asking;
    /** One capture at a time: two frames would mean two consent dialogs. */
    private static final AtomicBoolean busy = new AtomicBoolean();

    private ScreenCapture() {}

    /** From Android 14 one consent and one projection serve one capture. */
    private static boolean singleUse() {
        return Build.VERSION.SDK_INT >= 34;
    }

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
        if (singleUse()) return false;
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
                if (left <= 0) {
                    // Nobody answered: let the next request ask again instead
                    // of waiting forever on a dialog that is gone.
                    asking = false;
                    lock.notifyAll();
                    break;
                }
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

    /** Returns a projection to capture with, asking for consent when needed. */
    private static MediaProjection projection(Context context) throws Exception {
        boolean single = singleUse();
        synchronized (lock) {
            if (!single && projection != null) return projection;
        }
        Intent data = consent(context, 12_000);
        if (data == null) throw new Exception(context.getString(R.string.screen_denied));
        // Android 14 wants the media projection type running before the
        // projection is taken.
        if (context instanceof CoreService) ((CoreService) context).promoteProjection();
        MediaProjectionManager manager = (MediaProjectionManager) context.getSystemService(Context.MEDIA_PROJECTION_SERVICE);
        synchronized (lock) {
            consentData = null; // one consent makes one projection
        }
        final MediaProjection made = manager.getMediaProjection(Activity.RESULT_OK, data);
        if (made == null) throw new Exception(context.getString(R.string.screen_denied));
        try {
            made.registerCallback(new MediaProjection.Callback() {
                @Override
                public void onStop() {
                    synchronized (lock) {
                        if (projection == made) projection = null;
                        consentData = null;
                        lock.notifyAll();
                    }
                }
            }, new Handler(Looper.getMainLooper()));
        } catch (RuntimeException e) {
            // The projection was stopped before it could be used.
            made.stop();
            throw e;
        }
        synchronized (lock) {
            if (!single) projection = made;
        }
        return made;
    }

    /** Ends a projection that may not be used again. */
    private static void finish(MediaProjection made) {
        if (made == null || !singleUse()) return;
        try {
            made.stop();
        } catch (Exception ignored) {
            // It had stopped already.
        }
    }

    /** Captures one frame and sends it to the daemon as JPEG. */
    static void capture(Context context) {
        if (!busy.compareAndSet(false, true)) {
            post("host/screen", null, context.getString(R.string.screen_busy));
            return;
        }
        try {
            captureOne(context);
        } catch (Throwable e) {
            busy.set(false);
            Log.w(TAG, "capture", e);
            post("host/screen", null, message(e, context.getString(R.string.screen_empty)));
        }
    }

    private static void captureOne(Context context) throws Exception {
        final MediaProjection media = projection(context);
        DisplayMetrics metrics = context.getResources().getDisplayMetrics();
        final int width = metrics.widthPixels;
        final int height = metrics.heightPixels;
        int density = metrics.densityDpi;

        final ImageReader reader = ImageReader.newInstance(width, height, PixelFormat.RGBA_8888, 2);
        HandlerThread thread = new HandlerThread("capture");
        thread.start();
        final Handler handler = new Handler(thread.getLooper());
        final VirtualDisplay[] display = new VirtualDisplay[1];
        final boolean[] finished = {false};
        reader.setOnImageAvailableListener(new ImageReader.OnImageAvailableListener() {
            @Override
            public void onImageAvailable(ImageReader source) {
                if (finished[0]) return;
                finished[0] = true;
                byte[] jpeg = null;
                String error = null;
                try {
                    Image image = source.acquireLatestImage();
                    if (image == null) {
                        error = context.getString(R.string.screen_empty);
                    } else {
                        try {
                            jpeg = toJPEG(image, width, height);
                        } finally {
                            image.close();
                        }
                    }
                } catch (Throwable e) {
                    Log.w(TAG, "capture frame", e);
                    error = message(e, context.getString(R.string.screen_empty));
                } finally {
                    // Whatever happened, the reader, the display and the
                    // thread are given back, and the next capture may run.
                    source.close();
                    release(display);
                    thread.quitSafely();
                    busy.set(false);
                    finish(media);
                }
                if (jpeg != null) post("host/screen", jpeg, null);
                else post("host/screen", null, error);
            }
        }, handler);
        try {
            // The local projection, not the static field: from Android 14 the
            // field is never set because one projection serves one capture.
            display[0] = media.createVirtualDisplay("perekat", width, height, density,
                    DisplayManager.VIRTUAL_DISPLAY_FLAG_AUTO_MIRROR, reader.getSurface(), null, handler);
            if (display[0] == null) throw new Exception(context.getString(R.string.screen_empty));
        } catch (Exception e) {
            // Nothing will produce a frame: give back everything this capture
            // took, including a one-use projection.
            release(display);
            reader.close();
            thread.quitSafely();
            finish(media);
            throw e;
        }
        // A display that never produces a frame must not hold the reader and
        // its thread forever.
        handler.postDelayed(() -> {
            if (finished[0]) return;
            finished[0] = true;
            release(display);
            reader.close();
            thread.quitSafely();
            busy.set(false);
            finish(media);
            post("host/screen", null, context.getString(R.string.screen_empty));
        }, 10_000);
    }

    private static void release(VirtualDisplay[] display) {
        if (display[0] != null) {
            display[0].release();
            display[0] = null;
        }
    }

    private static String message(Throwable e, String fallback) {
        String text = e.getMessage();
        return text == null || text.isEmpty() ? fallback : text;
    }

    /** Turns the RGBA frame into a JPEG, dropping the row padding. */
    private static byte[] toJPEG(Image image, int width, int height) {
        Image.Plane plane = image.getPlanes()[0];
        ByteBuffer buffer = plane.getBuffer();
        int pixelStride = plane.getPixelStride();
        int rowStride = plane.getRowStride();
        int rowPadding = rowStride - pixelStride * width;
        Bitmap padded = null;
        try {
            padded = Bitmap.createBitmap(width + rowPadding / pixelStride, height, Bitmap.Config.ARGB_8888);
            padded.copyPixelsFromBuffer(buffer);
            Bitmap frame = Bitmap.createBitmap(padded, 0, 0, width, height);
            try {
                ByteArrayOutputStream out = new ByteArrayOutputStream();
                frame.compress(Bitmap.CompressFormat.JPEG, 80, out);
                return out.toByteArray();
            } finally {
                if (frame != padded) frame.recycle();
            }
        } finally {
            // Also when a bitmap could not be made: what was made is freed.
            if (padded != null) padded.recycle();
        }
    }

    /** Sends a frame, or why there is none, to the daemon's host bridge. */
    static void post(String path, byte[] data, String error) {
        CoreService.postHost(path, data, error);
    }
}
