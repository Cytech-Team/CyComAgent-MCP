package site.cytechteam.cycomagent.accessibility;

import android.accessibilityservice.AccessibilityServiceInfo;
import android.app.Activity;
import android.content.ClipData;
import android.content.ClipboardManager;
import android.content.Intent;
import android.os.Bundle;
import android.util.Base64;
import android.provider.Settings;
import android.view.accessibility.AccessibilityManager;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.TextView;
import android.widget.Toast;

import java.security.SecureRandom;
import java.util.List;

public final class MainActivity extends Activity {
    private TextView status;

    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);

        LinearLayout root = new LinearLayout(this);
        root.setOrientation(LinearLayout.VERTICAL);
        root.setPadding(32, 40, 32, 32);

        TextView title = new TextView(this);
        title.setText("CyCom Accessibility Bridge");
        title.setTextSize(24);
        title.setPadding(0, 0, 0, 20);
        root.addView(title);

        TextView explanation = new TextView(this);
        explanation.setText(
            "Connects CyComAgent to Android's built-in Accessibility API. " +
            "It can read visible UI labels, capture the screen, tap, long-press, drag and swipe.\n\n" +
            "No Shizuku, ADB, Root or USB debugging is required.\n\n" +
            "The bridge listens only on this device at 127.0.0.1:17331. " +
            "Screen access and gestures work only while you leave this accessibility service enabled."
        );
        explanation.setTextSize(16);
        root.addView(explanation);

        status = new TextView(this);
        status.setTextSize(16);
        status.setPadding(0, 28, 0, 20);
        root.addView(status);

        Button settings = new Button(this);
        settings.setText("Open Accessibility Settings");
        settings.setOnClickListener(v ->
            startActivity(new Intent(Settings.ACTION_ACCESSIBILITY_SETTINGS))
        );
        root.addView(settings);

        Button copyToken = new Button(this);
        copyToken.setText("Copy API token for Termux");
        copyToken.setOnClickListener(v -> {
            ClipboardManager clipboard = (ClipboardManager) getSystemService(CLIPBOARD_SERVICE);
            clipboard.setPrimaryClip(ClipData.newPlainText("CyCom Accessibility token", getBridgeToken()));
            Toast.makeText(this, "API token copied. Paste it into Termux using the setup command.", Toast.LENGTH_LONG).show();
        });
        root.addView(copyToken);

        Button refresh = new Button(this);
        refresh.setText("Check service status");
        refresh.setOnClickListener(v -> refreshStatus());
        root.addView(refresh);

        setContentView(root);
        refreshStatus();
    }

    @Override
    protected void onResume() {
        super.onResume();
        refreshStatus();
    }

    private String getBridgeToken() {
        android.content.SharedPreferences preferences = getSharedPreferences("cycom-accessibility", MODE_PRIVATE);
        String token = preferences.getString("bridge_token", "");
        if (token.isEmpty()) {
            byte[] secret = new byte[32];
            new SecureRandom().nextBytes(secret);
            token = Base64.encodeToString(secret, Base64.URL_SAFE | Base64.NO_PADDING | Base64.NO_WRAP);
            preferences.edit().putString("bridge_token", token).apply();
        }
        return token;
    }

    private void refreshStatus() {
        getBridgeToken();
        AccessibilityManager manager =
            (AccessibilityManager) getSystemService(ACCESSIBILITY_SERVICE);
        boolean enabled = false;
        if (manager != null) {
            List<AccessibilityServiceInfo> services =
                manager.getEnabledAccessibilityServiceList(
                    AccessibilityServiceInfo.FEEDBACK_ALL_MASK
                );
            String expected = getPackageName() + "/.CyComAccessibilityService";
            for (AccessibilityServiceInfo info : services) {
                if (info.getId() != null &&
                    (info.getId().equals(expected) ||
                     info.getId().endsWith("CyComAccessibilityService"))) {
                    enabled = true;
                    break;
                }
            }
        }
        status.setText(enabled
            ? "Status: ENABLED\nBridge endpoint: http://127.0.0.1:17331"
            : "Status: NOT ENABLED\nTap the button above and enable CyCom Accessibility.");
    }
}
