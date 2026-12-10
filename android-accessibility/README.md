# CyCom Accessibility Bridge (Android)

An optional companion app for CyComAgent-MCP on Android 11 (API 30) or later.

## What it provides

- Screenshot capture through Android AccessibilityService.takeScreenshot.
- Visible accessibility UI-tree inspection (password values are redacted).
- Tap, long-press, drag (hold-then-move), swipe, and scroll gestures.
- Home, Back, Recents, Notifications, and Quick Settings navigation.
- Text entry into the currently focused editable control.

## No Shizuku / ADB / root

This integration uses Android's official AccessibilityService API. It does not use Shizuku, adb, USB debugging, su, or root. The user must install this companion app and explicitly enable CyCom Accessibility in Android Settings > Accessibility.

The service listens on 127.0.0.1:17331 only and requires a random per-install bearer token. It is not exposed to the LAN or the public internet. Disable the Accessibility service in Android Settings to revoke its screen/UI access and gesture capability.

## Build

From this directory, with JDK 17, Android SDK Platform 35, and Gradle 8.11.1, run:

    gradle --no-daemon :app:assembleDebug

The APK is written to app/build/outputs/apk/debug/app-debug.apk.

Release builds use a stable signing key when these environment variables point
at a PKCS#12/JKS keystore:

    CYCOM_ANDROID_KEYSTORE            # path to the keystore file
    CYCOM_ANDROID_KEYSTORE_PASSWORD
    CYCOM_ANDROID_KEYSTORE_TYPE       # optional; defaults to PKCS12
    CYCOM_ANDROID_KEY_ALIAS
    CYCOM_ANDROID_KEY_PASSWORD

    gradle --no-daemon :app:assembleRelease

Without those variables `assembleRelease` produces an unsigned APK; the release
workflow falls back to a debug-signed APK when the repository signing secrets
are not configured. The unified release publishes the companion as
`cycom-accessibility.apk` alongside the platform binaries.

The release workflow reads the same values from repository secrets:
`CYCOM_ANDROID_KEYSTORE_BASE64` (base64-encoded PKCS#12),
`CYCOM_ANDROID_KEYSTORE_PASSWORD`, `CYCOM_ANDROID_KEY_ALIAS`, and
`CYCOM_ANDROID_KEY_PASSWORD`. Keep an offline backup of the keystore: Android
only accepts updates signed with the same key.

## Install and enable

The simplest path on Termux is:

    cycom accessibility install   # download the release APK and open the installer
    cycom accessibility setup     # token, policy opt-in and allowlist instructions

Manual steps:

1. Download `cycom-accessibility.apk` from the latest GitHub release (or build it).
2. Install the APK on the Android device.
3. Open CyCom Accessibility Bridge.
4. Tap Open Accessibility Settings.
5. Enable CyCom Accessibility and accept Android's disclosure.
6. Return to the app and confirm that the status is ENABLED.
7. Tap Copy API token for Termux.
8. Switch to Termux and run:

       mkdir -p ~/.config/cycomagent
       termux-clipboard-get | tr -d '\r\n' > ~/.config/cycomagent/android-accessibility-token
       chmod 600 ~/.config/cycomagent/android-accessibility-token

9. Opt in through `$HOME/.local/state/cycomagent/policy.json`:

       "allow_android_accessibility": true

   Optionally restrict which foreground apps may be read or controlled. An empty
   list permits every app once accessibility is enabled; patterns use the same
   glob matching as tool policy:

       "android_accessibility_packages": ["com.example.app", "org.example.*"]

10. Restart the runtime:

       sv restart cycomagent

11. The Android `desktop_capture`, `desktop_input`, `android_accessibility_status`,
    and `android_accessibility_tree` tools then use this companion automatically.

`android_accessibility_status` is always available so you can diagnose the
bridge. Capturing the screen, reading the UI tree, and sending input fail
closed until `allow_android_accessibility=true`. When a package allowlist is
configured, the runtime asks the companion for the foreground package
(`GET /foreground`) and refuses the operation if that package is not allowed.
Each UI-tree node also carries its `package` so callers can filter locally.

Android may block screenshots of secure windows or protected content. Some apps also expose incomplete accessibility trees. Those are OS/app restrictions, not Shizuku requirements.
