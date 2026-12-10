package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const accessibilityRepo = "Cytech-Team/CyComAgent-MCP"

var accessibilityReleasesURL = "https://api.github.com/repos/" + accessibilityRepo + "/releases?per_page=30"

func accessibilityShortcuts() []shortcut {
	return []shortcut{
		{"accessibility", "Android", "status|tree|setup|install", "CyCom Accessibility Bridge status, UI tree, setup and APK install", cmdAccessibility},
	}
}

func cmdAccessibility(s *sctx, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: cycom accessibility status|tree|setup|install")
	}
	switch args[0] {
	case "status":
		return accessibilityStatus(s)
	case "tree":
		return s.show("android_accessibility_tree", nil)
	case "setup":
		return accessibilitySetup(s, args[1:])
	case "install":
		return accessibilityInstall(s, args[1:])
	default:
		return fmt.Errorf("unknown accessibility command %q; usage: cycom accessibility status|tree|setup|install", args[0])
	}
}

func accessibilityStatus(s *sctx) error {
	m, err := s.tool("android_accessibility_status", nil)
	if err != nil {
		return err
	}
	if s.json {
		return s.dump(m)
	}
	fmt.Fprintln(s.w, "CyCom Accessibility Bridge")
	fmt.Fprintf(s.w, "├── Available: %t\n", m["available"] == true)
	if v := str(m, "adapter"); v != "" {
		fmt.Fprintf(s.w, "├── Adapter:   %s\n", v)
	}
	if v := str(m, "endpoint"); v != "" {
		fmt.Fprintf(s.w, "├── Endpoint:  %s\n", v)
	}
	if v := str(m, "service_enabled"); v != "" {
		fmt.Fprintf(s.w, "├── Enabled:   %s\n", v)
	}
	if v := str(m, "sdk"); v != "" {
		fmt.Fprintf(s.w, "├── Android:   API %s\n", v)
	}
	if w, h := str(m, "width"), str(m, "height"); w != "" && h != "" {
		fmt.Fprintf(s.w, "├── Screen:    %sx%s\n", w, h)
	}
	if allowed, ok := m["policy_allowed"].(bool); ok {
		state := "denied"
		if allowed {
			state = "allowed"
		}
		fmt.Fprintf(s.w, "├── Policy:    %s (allow_android_accessibility)\n", state)
	}
	if packages, ok := m["packages"].([]any); ok && len(packages) > 0 {
		names := make([]string, 0, len(packages))
		for _, pkg := range packages {
			names = append(names, fmt.Sprint(pkg))
		}
		fmt.Fprintf(s.w, "├── Allowlist: %s\n", strings.Join(names, ", "))
	}
	fmt.Fprintf(s.w, "└── Shizuku:   not required\n")
	if v := str(m, "error"); v != "" {
		fmt.Fprintf(s.w, "\nError: %s\n", v)
		if hint := str(m, "setup"); hint != "" {
			fmt.Fprintf(s.w, "Setup: %s\n", hint)
		}
		fmt.Fprintln(s.w, "Run `cycom accessibility setup` for step-by-step instructions.")
	}
	return nil
}

func accessibilitySetup(s *sctx, args []string) error {
	openSettings := false
	for _, arg := range args {
		switch arg {
		case "--open":
			openSettings = true
		case "":
		default:
			return errors.New("usage: cycom accessibility setup [--open]")
		}
	}
	if openSettings {
		if runtime.GOOS != "android" {
			return errors.New("--open is supported only on Android/Termux")
		}
		cmd := exec.Command("am", "start", "-a", "android.settings.ACCESSIBILITY_SETTINGS")
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("open accessibility settings: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	home := s.env.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	token := filepath.Join(home, ".config", "cycomagent", "android-accessibility-token")
	fmt.Fprintf(s.w, `CyCom Accessibility Bridge setup

1. Install the companion APK:
     cycom accessibility install
2. Open "CyCom Accessibility Bridge" and tap "Open Accessibility Settings".
3. Enable "CyCom Accessibility" and accept Android's disclosure.
4. In the companion app, tap "Copy API token for Termux".
5. In Termux, save the token and restart the runtime:
     mkdir -p %s
     termux-clipboard-get | tr -d '\r\n' > %s
     chmod 600 %s
     sv restart cycomagent
6. Opt in through policy (~/.local/state/cycomagent/policy.json):
     "allow_android_accessibility": true
   Optionally restrict which apps may be read or controlled:
     "android_accessibility_packages": ["com.example.app"]

No Shizuku, ADB, USB debugging, or root is used. Disable the service in
Android Settings > Accessibility to revoke access at any time.
`, filepath.Dir(token), token, token)
	return nil
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
	Digest             string `json:"digest"`
}

type githubRelease struct {
	TagName    string        `json:"tag_name"`
	Draft      bool          `json:"draft"`
	Prerelease bool          `json:"prerelease"`
	Assets     []githubAsset `json:"assets"`
}

type accessibilityDownload struct {
	APK      githubAsset
	Checksum githubAsset
	Tag      string
}

func selectAccessibilityDownload(releases []githubRelease) (accessibilityDownload, error) {
	for _, release := range releases {
		if release.Draft {
			continue
		}
		var download accessibilityDownload
		for _, asset := range release.Assets {
			name := strings.ToLower(asset.Name)
			switch {
			case strings.HasSuffix(name, ".apk") && strings.Contains(name, "accessibility") && download.APK.Name == "":
				download.APK = asset
			case strings.Contains(name, "sha256sums"):
				download.Checksum = asset
			}
		}
		if download.APK.Name != "" {
			download.Tag = release.TagName
			return download, nil
		}
	}
	return accessibilityDownload{}, errors.New("no accessibility APK asset found in GitHub releases; pass --url or publish a release containing cycom-accessibility.apk")
}

func (d accessibilityDownload) checksumFor(name string, body []byte) string {
	for _, line := range strings.Split(string(body), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		file := strings.TrimPrefix(fields[1], "*")
		if file == name {
			return "sha256:" + strings.ToLower(fields[0])
		}
	}
	return ""
}

func accessibilityInstall(s *sctx, args []string) error {
	fs := flag.NewFlagSet("accessibility install", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	from := fs.String("url", "", "download the APK from an explicit URL")
	dest := fs.String("dest", "", "APK download path")
	sum := fs.String("sha256", "", "expected SHA-256 for --url (hex or sha256:hex)")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("accessibility install: %w", err)
	}
	if fs.NArg() != 0 {
		return errors.New("usage: cycom accessibility install [--url URL [--sha256 HEX]] [--dest PATH]")
	}
	home := s.env.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	path := *dest
	if path == "" {
		path = filepath.Join(home, ".cache", "cycomagent", "cycom-accessibility.apk")
	}

	ctx, cancel := context.WithTimeout(s.ctx, 3*time.Minute)
	defer cancel()
	client := &http.Client{Timeout: 2 * time.Minute}
	if *from != "" {
		if err := fetchFile(ctx, client, *from, path, *sum); err != nil {
			return err
		}
	} else {
		download, err := resolveAccessibilityDownload(ctx, client)
		if err != nil {
			return err
		}
		digest, err := expectedAccessibilityDigest(ctx, client, download)
		if err != nil {
			return err
		}
		if err := fetchFile(ctx, client, download.APK.BrowserDownloadURL, path, digest); err != nil {
			return err
		}
		fmt.Fprintf(s.w, "Downloaded %s from release %s\n", download.APK.Name, download.Tag)
	}
	fmt.Fprintf(s.w, "APK: %s\n", path)

	if runtime.GOOS != "android" {
		fmt.Fprintln(s.w, "Install this APK on an Android device; skipping the APK installer on this host.")
		return nil
	}
	opener, err := exec.LookPath("termux-open")
	if err != nil {
		fmt.Fprintln(s.w, "termux-open is not installed; install the APK manually from the path above.")
		return nil
	}
	cmd := exec.CommandContext(ctx, opener, "--content-type", "application/vnd.android.package-archive", path)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("open APK installer: %w: %s", err, strings.TrimSpace(string(out)))
	}
	fmt.Fprintln(s.w, "Android package installer opened. Follow the prompts, then run `cycom accessibility setup`.")
	return nil
}

func expectedAccessibilityDigest(ctx context.Context, client *http.Client, download accessibilityDownload) (string, error) {
	if download.APK.Digest != "" {
		return download.APK.Digest, nil
	}
	if download.Checksum.BrowserDownloadURL == "" {
		return "", nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, download.Checksum.BrowserDownloadURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "cycom-cli")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("download release checksums: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download release checksums: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	digest := download.checksumFor(download.APK.Name, body)
	if digest == "" {
		return "", fmt.Errorf("release checksums do not list %s", download.APK.Name)
	}
	return digest, nil
}

func resolveAccessibilityDownload(ctx context.Context, client *http.Client) (accessibilityDownload, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, accessibilityReleasesURL, nil)
	if err != nil {
		return accessibilityDownload{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "cycom-cli")
	resp, err := client.Do(req)
	if err != nil {
		return accessibilityDownload{}, fmt.Errorf("query GitHub releases: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return accessibilityDownload{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return accessibilityDownload{}, fmt.Errorf("query GitHub releases: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var releases []githubRelease
	if err := json.Unmarshal(body, &releases); err != nil {
		return accessibilityDownload{}, fmt.Errorf("decode GitHub releases: %w", err)
	}
	return selectAccessibilityDownload(releases)
}

func fetchFile(ctx context.Context, client *http.Client, url, dest, digest string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "cycom-cli")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: HTTP %d", url, resp.StatusCode)
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	tmp := dest + ".tmp"
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	hasher := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(file, hasher), io.LimitReader(resp.Body, 128<<20))
	closeErr := file.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("download %s: %w", url, copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return closeErr
	}
	if n == 0 {
		_ = os.Remove(tmp)
		return errors.New("downloaded APK is empty")
	}
	if digest != "" {
		want := strings.TrimPrefix(strings.ToLower(digest), "sha256:")
		got := hex.EncodeToString(hasher.Sum(nil))
		if want != got {
			_ = os.Remove(tmp)
			return fmt.Errorf("APK checksum mismatch: expected %s, got %s", want, got)
		}
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
