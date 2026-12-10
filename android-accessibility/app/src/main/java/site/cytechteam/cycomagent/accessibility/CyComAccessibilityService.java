package site.cytechteam.cycomagent.accessibility;

import android.accessibilityservice.AccessibilityService;
import android.accessibilityservice.GestureDescription;
import android.graphics.Bitmap;
import android.graphics.ColorSpace;
import android.hardware.HardwareBuffer;
import android.graphics.Path;
import android.graphics.Rect;
import android.os.Bundle;
import android.os.Handler;
import android.os.Looper;
import android.util.DisplayMetrics;
import android.util.Log;
import android.view.Display;
import android.view.accessibility.AccessibilityNodeInfo;

import org.json.JSONArray;
import org.json.JSONObject;

import java.io.BufferedInputStream;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.ServerSocket;
import java.net.Socket;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.Locale;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.FutureTask;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicReference;

public final class CyComAccessibilityService extends AccessibilityService {
    private static final String TAG = "CyComAccessibility";
    private static final int PORT = 17331;
    private static final int MAX_REQUEST_BYTES = 64 * 1024;
    private static final int MAX_UI_NODES = 600;
    private final Handler mainHandler = new Handler(Looper.getMainLooper());
    private volatile boolean running;
    private ServerSocket serverSocket;
    private Thread serverThread;

    @Override
    protected void onServiceConnected() {
        super.onServiceConnected();
        startBridge();
    }

    @Override
    public void onAccessibilityEvent(android.view.accessibility.AccessibilityEvent event) {
        // The runtime reads the live tree on demand; events are not persisted.
    }

    @Override
    public void onInterrupt() {
        stopBridge();
    }

    @Override
    public boolean onUnbind(android.content.Intent intent) {
        stopBridge();
        return super.onUnbind(intent);
    }

    @Override
    public void onDestroy() {
        stopBridge();
        super.onDestroy();
    }

    private synchronized void startBridge() {
        if (running) return;
        running = true;
        serverThread = new Thread(this::serve, "cycom-accessibility-http");
        serverThread.setDaemon(true);
        serverThread.start();
    }

    private synchronized void stopBridge() {
        running = false;
        if (serverSocket != null) {
            try { serverSocket.close(); } catch (IOException ignored) {}
            serverSocket = null;
        }
        serverThread = null;
    }

    private void serve() {
        try (ServerSocket server = new ServerSocket()) {
            server.setReuseAddress(true);
            server.bind(new InetSocketAddress(InetAddress.getByName("127.0.0.1"), PORT), 16);
            serverSocket = server;
            while (running) {
                Socket client = server.accept();
                Thread worker = new Thread(() -> handleClient(client), "cycom-accessibility-client");
                worker.setDaemon(true);
                worker.start();
            }
        } catch (IOException e) {
            if (running) Log.e(TAG, "Local bridge stopped", e);
        } finally {
            running = false;
            serverSocket = null;
        }
    }

    private void handleClient(Socket socket) {
        try (Socket client = socket) {
            client.setSoTimeout(12000);
            BufferedInputStream input = new BufferedInputStream(client.getInputStream());
            String requestLine = readLine(input);
            if (requestLine == null || requestLine.isEmpty()) return;
            String[] request = requestLine.split(" ", 3);
            if (request.length < 2) {
                respondJSON(client, 400, error("malformed request"));
                return;
            }

            int contentLength = 0;
            String authorization = "";
            int headerBytes = requestLine.length();
            String line;
            while ((line = readLine(input)) != null && !line.isEmpty()) {
                headerBytes += line.length();
                if (headerBytes > 16384) {
                    respondJSON(client, 413, error("headers too large"));
                    return;
                }
                int separator = line.indexOf(':');
                if (separator > 0) {
                    String name = line.substring(0, separator).trim();
                    String value = line.substring(separator + 1).trim();
                    if (name.equalsIgnoreCase("Content-Length")) {
                        contentLength = Integer.parseInt(value);
                    } else if (name.equalsIgnoreCase("Authorization")) {
                        authorization = value;
                    }
                }
            }
            if (!isAuthorized(authorization)) {
                respondJSON(client, 401, error("unauthorized"));
                return;
            }
            if (contentLength < 0 || contentLength > MAX_REQUEST_BYTES) {
                respondJSON(client, 413, error("request body too large"));
                return;
            }
            byte[] body = readExactly(input, contentLength);
            route(client, request[0], request[1], body);
        } catch (Exception e) {
            Log.w(TAG, "Request failed", e);
        }
    }

    private static String readLine(BufferedInputStream input) throws IOException {
        ByteArrayOutputStream line = new ByteArrayOutputStream();
        int value;
        while ((value = input.read()) != -1) {
            if (value == '\n') break;
            if (value != '\r') line.write(value);
            if (line.size() > 16384) throw new IOException("HTTP header line too large");
        }
        if (value == -1 && line.size() == 0) return null;
        return line.toString(StandardCharsets.UTF_8.name());
    }

    private static byte[] readExactly(BufferedInputStream input, int length) throws IOException {
        byte[] bytes = new byte[length];
        int offset = 0;
        while (offset < length) {
            int n = input.read(bytes, offset, length - offset);
            if (n < 0) throw new IOException("incomplete request body");
            offset += n;
        }
        return bytes;
    }

    private boolean isAuthorized(String authorization) {
        String expected = getSharedPreferences("cycom-accessibility", MODE_PRIVATE)
            .getString("bridge_token", "");
        if (expected.isEmpty() || authorization == null) return false;
        byte[] expectedBytes = ("Bearer " + expected).getBytes(StandardCharsets.UTF_8);
        byte[] providedBytes = authorization.getBytes(StandardCharsets.UTF_8);
        return MessageDigest.isEqual(expectedBytes, providedBytes);
    }

    private void route(Socket client, String method, String path, byte[] body) throws Exception {
        if ("GET".equals(method) && "/health".equals(path)) {
            JSONObject result = new JSONObject();
            DisplayMetrics metrics = getResources().getDisplayMetrics();
            result.put("ok", true);
            result.put("service_enabled", true);
            result.put("sdk", android.os.Build.VERSION.SDK_INT);
            result.put("width", metrics.widthPixels);
            result.put("height", metrics.heightPixels);
            result.put("port", PORT);
            respondJSON(client, 200, result);
            return;
        }
        if ("GET".equals(method) && "/screenshot".equals(path)) {
            byte[] png = captureScreenshot();
            if (png == null || png.length < 8) {
                respondJSON(client, 500, error("Android did not return a screenshot. Check screen-capture restrictions and try again."));
            } else {
                respond(client, 200, "image/png", png);
            }
            return;
        }
        if ("GET".equals(method) && "/ui".equals(path)) {
            JSONObject tree = readAccessibilityTree();
            respondJSON(client, 200, tree);
            return;
        }
        if ("GET".equals(method) && "/foreground".equals(path)) {
            respondJSON(client, 200, readForeground());
            return;
        }
        if (!"POST".equals(method)) {
            respondJSON(client, 405, error("method not allowed"));
            return;
        }

        JSONObject input = new JSONObject(new String(body, StandardCharsets.UTF_8));
        if ("/gesture".equals(path)) {
            JSONObject result = "drag".equals(input.optString("action"))
                ? performDrag(input) : performGesture(input);
            respondJSON(client, result.optBoolean("ok") ? 200 : 400, result);
        } else if ("/key".equals(path)) {
            JSONObject result = performGlobalKey(input.optString("key", ""));
            respondJSON(client, result.optBoolean("ok") ? 200 : 400, result);
        } else if ("/text".equals(path)) {
            JSONObject result = setFocusedText(input.optString("text", ""));
            respondJSON(client, result.optBoolean("ok") ? 200 : 400, result);
        } else {
            respondJSON(client, 404, error("unknown endpoint"));
        }
    }

    private byte[] captureScreenshot() throws Exception {
        CountDownLatch done = new CountDownLatch(1);
        AtomicReference<byte[]> image = new AtomicReference<>();
        AtomicReference<String> failure = new AtomicReference<>();
        mainHandler.post(() -> {
            try {
                takeScreenshot(Display.DEFAULT_DISPLAY, getMainExecutor(), new TakeScreenshotCallback() {
                    @Override
                    public void onSuccess(ScreenshotResult result) {
                        HardwareBuffer buffer = result.getHardwareBuffer();
                        if (buffer == null) {
                            failure.set("screenshot callback returned no hardware buffer");
                            done.countDown();
                            return;
                        }
                        Bitmap hardware = null;
                        Bitmap software = null;
                        try {
                            ColorSpace colorSpace = result.getColorSpace();
                            hardware = Bitmap.wrapHardwareBuffer(buffer, colorSpace);
                            if (hardware == null) {
                                failure.set("could not wrap screenshot buffer");
                                return;
                            }
                            software = hardware.copy(Bitmap.Config.ARGB_8888, false);
                            if (software == null) {
                                failure.set("could not copy screenshot bitmap");
                                return;
                            }
                            ByteArrayOutputStream output = new ByteArrayOutputStream();
                            if (!software.compress(Bitmap.CompressFormat.PNG, 100, output)) {
                                failure.set("PNG encoding failed");
                                return;
                            }
                            image.set(output.toByteArray());
                        } catch (Exception e) {
                            failure.set(e.toString());
                        } finally {
                            if (software != null) software.recycle();
                            if (hardware != null) hardware.recycle();
                            if (buffer != null) buffer.close();
                            done.countDown();
                        }
                    }

                    @Override
                    public void onFailure(int errorCode) {
                        failure.set("takeScreenshot failed with code " + errorCode);
                        done.countDown();
                    }
                });
            } catch (Exception e) {
                failure.set(e.toString());
                done.countDown();
            }
        });
        if (!done.await(8, TimeUnit.SECONDS)) {
            throw new IOException("screenshot timed out");
        }
        if (image.get() == null) {
            throw new IOException(failure.get() == null ? "screenshot failed" : failure.get());
        }
        return image.get();
    }

    private JSONObject performDrag(JSONObject input) throws Exception {
        float startX = (float) input.optDouble("start_x", -1);
        float startY = (float) input.optDouble("start_y", -1);
        float endX = (float) input.optDouble("end_x", -1);
        float endY = (float) input.optDouble("end_y", -1);
        DisplayMetrics metrics = getResources().getDisplayMetrics();
        if (startX < 0 || startY < 0 || endX < 0 || endY < 0 ||
            startX >= metrics.widthPixels || endX >= metrics.widthPixels ||
            startY >= metrics.heightPixels || endY >= metrics.heightPixels) {
            return error("drag coordinates must be within the display bounds");
        }
        if (startX == endX && startY == endY) {
            return error("drag requires different start and end coordinates");
        }

        int holdDuration = Math.max(400, Math.min(input.optInt("hold_ms", 650), 1600));
        int dragDuration = Math.max(100, Math.min(input.optInt("duration_ms", 450), 4000));
        float anchorX = startX + 0.01f;
        float anchorY = startY + 0.01f;

        Path holdPath = new Path();
        holdPath.moveTo(startX, startY);
        holdPath.lineTo(anchorX, anchorY);
        GestureDescription.StrokeDescription holdStroke =
            new GestureDescription.StrokeDescription(holdPath, 0, holdDuration, true);
        GestureDescription holdGesture = new GestureDescription.Builder()
            .addStroke(holdStroke)
            .build();

        CountDownLatch done = new CountDownLatch(1);
        AtomicReference<Boolean> completed = new AtomicReference<>(false);
        AtomicReference<String> failure = new AtomicReference<>();
        mainHandler.post(() -> {
            boolean dispatched = dispatchGesture(holdGesture, new GestureResultCallback() {
                @Override
                public void onCompleted(GestureDescription description) {
                    try {
                        Path dragPath = new Path();
                        dragPath.moveTo(anchorX, anchorY);
                        dragPath.lineTo(endX, endY);
                        GestureDescription.StrokeDescription continuation =
                            holdStroke.continueStroke(dragPath, 0, dragDuration, false);
                        GestureDescription dragGesture = new GestureDescription.Builder()
                            .addStroke(continuation)
                            .build();
                        boolean dragDispatched = dispatchGesture(dragGesture, new GestureResultCallback() {
                            @Override
                            public void onCompleted(GestureDescription description) {
                                completed.set(true);
                                done.countDown();
                            }

                            @Override
                            public void onCancelled(GestureDescription description) {
                                failure.set("Android cancelled the drag movement");
                                done.countDown();
                            }
                        }, mainHandler);
                        if (!dragDispatched) {
                            failure.set("Android rejected the drag movement");
                            done.countDown();
                        }
                    } catch (Exception e) {
                        failure.set(e.toString());
                        done.countDown();
                    }
                }

                @Override
                public void onCancelled(GestureDescription description) {
                    failure.set("Android cancelled the long-press phase of the drag");
                    done.countDown();
                }
            }, mainHandler);
            if (!dispatched) {
                failure.set("Android rejected the long-press phase of the drag");
                done.countDown();
            }
        });

        if (!done.await(12, TimeUnit.SECONDS)) return error("drag timed out");
        if (!completed.get()) {
            return error(failure.get() == null ? "drag did not complete" : failure.get());
        }
        JSONObject result = new JSONObject();
        result.put("ok", true);
        result.put("adapter", "android-accessibility-service");
        result.put("action", "drag");
        return result;
    }

    private JSONObject performGesture(JSONObject input) throws Exception {
        String action = input.optString("action", "");
        float x = (float) input.optDouble("x", 0);
        float y = (float) input.optDouble("y", 0);
        int duration = input.optInt("duration_ms", 0);
        Path path = new Path();

        if ("tap".equals(action)) {
            path.moveTo(x, y);
            path.lineTo(x + 1.0f, y + 1.0f);
            duration = duration <= 0 ? 100 : duration;
        } else if ("long_press".equals(action)) {
            path.moveTo(x, y);
            path.lineTo(x, y + 0.1f);
            duration = duration <= 0 ? 850 : duration;
        } else if ("swipe".equals(action)) {
            float startX = (float) input.optDouble("start_x", -1);
            float startY = (float) input.optDouble("start_y", -1);
            float endX = (float) input.optDouble("end_x", -1);
            float endY = (float) input.optDouble("end_y", -1);
            DisplayMetrics metrics = getResources().getDisplayMetrics();
            if (startX < 0 || startY < 0 || endX < 0 || endY < 0 ||
                startX >= metrics.widthPixels || endX >= metrics.widthPixels ||
                startY >= metrics.heightPixels || endY >= metrics.heightPixels ||
                (startX == endX && startY == endY)) {
                return error("swipe coordinates must be different and within the display bounds");
            }
            path.moveTo(startX, startY);
            path.lineTo(endX, endY);
            duration = duration <= 0 ? 450 : duration;
        } else if ("scroll".equals(action)) {
            DisplayMetrics metrics = getResources().getDisplayMetrics();
            float centerX = metrics.widthPixels / 2.0f;
            float centerY = metrics.heightPixels / 2.0f;
            int dx = input.optInt("delta_x", 0);
            int dy = input.optInt("delta_y", 0);
            path.moveTo(centerX, centerY);
            path.lineTo(centerX - dx, centerY - dy);
            duration = duration <= 0 ? 450 : duration;
        } else {
            return error("unsupported gesture action");
        }

        duration = Math.max(50, Math.min(duration, 5000));
        GestureDescription gesture = new GestureDescription.Builder()
            .addStroke(new GestureDescription.StrokeDescription(path, 0, duration))
            .build();

        CountDownLatch done = new CountDownLatch(1);
        AtomicReference<Boolean> completed = new AtomicReference<>(false);
        mainHandler.post(() -> {
            boolean dispatched = dispatchGesture(gesture, new GestureResultCallback() {
                @Override
                public void onCompleted(GestureDescription description) {
                    completed.set(true);
                    done.countDown();
                }
                @Override
                public void onCancelled(GestureDescription description) {
                    completed.set(false);
                    done.countDown();
                }
            }, mainHandler);
            if (!dispatched) done.countDown();
        });

        if (!done.await(7, TimeUnit.SECONDS)) return error("gesture timed out");
        if (!completed.get()) return error("Android rejected or cancelled the gesture");
        JSONObject result = new JSONObject();
        result.put("ok", true);
        result.put("adapter", "android-accessibility-service");
        result.put("action", action);
        return result;
    }

    private JSONObject performGlobalKey(String key) throws Exception {
        int action;
        switch (key.trim().toLowerCase(Locale.ROOT)) {
            case "home": action = GLOBAL_ACTION_HOME; break;
            case "back": action = GLOBAL_ACTION_BACK; break;
            case "recents":
            case "app_switch": action = GLOBAL_ACTION_RECENTS; break;
            case "notifications": action = GLOBAL_ACTION_NOTIFICATIONS; break;
            case "quick_settings": action = GLOBAL_ACTION_QUICK_SETTINGS; break;
            case "power_dialog": action = GLOBAL_ACTION_POWER_DIALOG; break;
            default: return error("supported accessibility keys: home, back, recents, notifications, quick_settings, power_dialog");
        }
        JSONObject result = new JSONObject();
        result.put("ok", performGlobalAction(action));
        result.put("adapter", "android-accessibility-service");
        result.put("key", key);
        return result;
    }

    private JSONObject setFocusedText(String value) throws Exception {
        return callOnMain(() -> {
            AccessibilityNodeInfo root = getRootInActiveWindow();
            if (root == null) return error("no active accessibility window");
            AccessibilityNodeInfo focused = root.findFocus(AccessibilityNodeInfo.FOCUS_INPUT);
            if (focused == null) focused = findEditable(root, 0);
            if (focused == null) {
                root.recycle();
                return error("no focused editable field");
            }
            Bundle arguments = new Bundle();
            arguments.putCharSequence(AccessibilityNodeInfo.ACTION_ARGUMENT_SET_TEXT_CHARSEQUENCE, value);
            boolean ok = focused.performAction(AccessibilityNodeInfo.ACTION_SET_TEXT, arguments);
            if (focused != root) focused.recycle();
            root.recycle();
            JSONObject result = new JSONObject();
            result.put("ok", ok);
            result.put("adapter", "android-accessibility-service");
            return result;
        });
    }

    private AccessibilityNodeInfo findEditable(AccessibilityNodeInfo node, int depth) {
        if (node == null || depth > 16) return null;
        if (node.isEditable() && node.isEnabled()) return AccessibilityNodeInfo.obtain(node);
        for (int i = 0; i < node.getChildCount(); i++) {
            AccessibilityNodeInfo child = node.getChild(i);
            AccessibilityNodeInfo found = findEditable(child, depth + 1);
            if (child != null) child.recycle();
            if (found != null) return found;
        }
        return null;
    }

    private JSONObject readAccessibilityTree() throws Exception {
        return callOnMain(() -> {
            JSONObject result = new JSONObject();
            result.put("adapter", "android-accessibility-service");
            result.put("package", getPackageName());
            AccessibilityNodeInfo root = getRootInActiveWindow();
            if (root == null) {
                result.put("available", false);
                result.put("nodes", new JSONArray());
                return result;
            }
            result.put("available", true);
            result.put("foreground_package", safe(root.getPackageName()));
            result.put("root", nodeToJSON(root, 0, new int[]{0}));
            root.recycle();
            return result;
        });
    }

    private JSONObject readForeground() throws Exception {
        return callOnMain(() -> {
            JSONObject result = new JSONObject();
            AccessibilityNodeInfo root = getRootInActiveWindow();
            if (root == null) {
                result.put("ok", false);
                result.put("error", "no active accessibility window");
                return result;
            }
            try {
                result.put("ok", true);
                result.put("package", safe(root.getPackageName()));
                result.put("class", safe(root.getClassName()));
            } finally {
                root.recycle();
            }
            return result;
        });
    }

    private JSONObject nodeToJSON(AccessibilityNodeInfo node, int depth, int[] count) throws Exception {
        JSONObject value = new JSONObject();
        Rect bounds = new Rect();
        node.getBoundsInScreen(bounds);
        value.put("text", node.isPassword() ? "" : safe(node.getText()));
        value.put("content_description", safe(node.getContentDescription()));
        value.put("view_id", safe(node.getViewIdResourceName()));
        value.put("class", safe(node.getClassName()));
        value.put("package", safe(node.getPackageName()));
        value.put("bounds", new JSONArray().put(bounds.left).put(bounds.top).put(bounds.right).put(bounds.bottom));
        value.put("clickable", node.isClickable());
        value.put("editable", node.isEditable());
        value.put("scrollable", node.isScrollable());
        value.put("focusable", node.isFocusable());
        value.put("focused", node.isFocused());
        value.put("enabled", node.isEnabled());

        JSONArray children = new JSONArray();
        if (depth < 18 && count[0] < MAX_UI_NODES) {
            for (int i = 0; i < node.getChildCount() && count[0] < MAX_UI_NODES; i++) {
                AccessibilityNodeInfo child = node.getChild(i);
                if (child == null) continue;
                count[0]++;
                children.put(nodeToJSON(child, depth + 1, count));
                child.recycle();
            }
        }
        value.put("children", children);
        return value;
    }

    private static String safe(CharSequence value) {
        return value == null ? "" : value.toString();
    }

    private <T> T callOnMain(java.util.concurrent.Callable<T> callable) throws Exception {
        FutureTask<T> task = new FutureTask<>(callable);
        mainHandler.post(task);
        return task.get(6, TimeUnit.SECONDS);
    }

    private static JSONObject error(String message) {
        JSONObject result = new JSONObject();
        try {
            result.put("ok", false);
            result.put("error", message == null ? "unknown error" : message);
        } catch (Exception ignored) {}
        return result;
    }

    private static void respondJSON(Socket socket, int status, JSONObject body) throws IOException {
        respond(socket, status, "application/json; charset=utf-8",
            body.toString().getBytes(StandardCharsets.UTF_8));
    }

    private static void respond(Socket socket, int status, String type, byte[] body) throws IOException {
        String reason = status == 200 ? "OK" :
            status == 400 ? "Bad Request" :
            status == 401 ? "Unauthorized" :
            status == 404 ? "Not Found" :
            status == 405 ? "Method Not Allowed" :
            status == 413 ? "Payload Too Large" : "Internal Server Error";
        OutputStream output = socket.getOutputStream();
        String headers = "HTTP/1.1 " + status + " " + reason + "\r\n" +
            "Content-Type: " + type + "\r\n" +
            "Content-Length: " + body.length + "\r\n" +
            "Cache-Control: no-store\r\n" +
            "Connection: close\r\n\r\n";
        output.write(headers.getBytes(StandardCharsets.US_ASCII));
        output.write(body);
        output.flush();
    }
}
