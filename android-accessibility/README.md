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

The repository CI also builds and uploads the debug APK as the cycom-accessibility-debug-apk artifact.

## Install and enable

1. Install app-debug.apk on the Android device.
2. Open CyCom Accessibility Bridge.
3. Tap Open Accessibility Settings.
4. Enable CyCom Accessibility and accept Android's disclosure.
5. Return to the app and confirm that the status is ENABLED.
6. Tap Copy API token for Termux.
7. Switch to Termux and run:

       mkdir -p ~/.config/cycomagent
       termux-clipboard-get | tr -d '\r\n' > ~/.config/cycomagent/android-accessibility-token
       chmod 600 ~/.config/cycomagent/android-accessibility-token
       sv restart cycomagent

8. The Android desktop_capture, desktop_input, android_accessibility_status, and android_accessibility_tree tools then use this companion automatically.

Android may block screenshots of secure windows or protected content. Some apps also expose incomplete accessibility trees. Those are OS/app restrictions, not Shizuku requirements.
