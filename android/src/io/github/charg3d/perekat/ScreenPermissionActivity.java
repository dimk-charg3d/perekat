package io.github.charg3d.perekat;

import android.app.Activity;
import android.content.Intent;
import android.media.projection.MediaProjectionManager;
import android.os.Bundle;

/**
 * Asks the user, once, whether the phone's screen may be captured. Android
 * shows this dialog only for an activity, so this invisible one stands in for
 * the service and passes the answer back to ScreenCapture.
 */
public class ScreenPermissionActivity extends Activity {
    private static final int ASK = 1;

    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        // A recreated activity must not open a second dialog.
        if (state != null) return;
        MediaProjectionManager manager = (MediaProjectionManager) getSystemService(MEDIA_PROJECTION_SERVICE);
        startActivityForResult(manager.createScreenCaptureIntent(), ASK);
    }

    @Override
    protected void onActivityResult(int request, int result, Intent data) {
        if (request != ASK) return;
        ScreenCapture.onConsent(result, data);
        finish();
    }
}
