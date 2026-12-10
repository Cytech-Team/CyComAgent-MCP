package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSelectAccessibilityDownload(t *testing.T) {
	releases := []githubRelease{
		{TagName: "v2-draft", Draft: true, Assets: []githubAsset{{Name: "cycom-accessibility.apk", BrowserDownloadURL: "draft"}}},
		{TagName: "v1", Assets: []githubAsset{
			{Name: "SHA256SUMS-sync", BrowserDownloadURL: "https://example.test/sums"},
			{Name: "cycom-accessibility.apk", BrowserDownloadURL: "https://example.test/apk", Digest: "sha256:abc"},
		}},
	}
	download, err := selectAccessibilityDownload(releases)
	if err != nil {
		t.Fatal(err)
	}
	if download.Tag != "v1" || download.APK.BrowserDownloadURL != "https://example.test/apk" {
		t.Fatalf("got %+v", download)
	}
	if download.Checksum.BrowserDownloadURL != "https://example.test/sums" {
		t.Fatalf("checksum asset = %+v", download.Checksum)
	}
	if _, err := selectAccessibilityDownload([]githubRelease{{TagName: "empty"}}); err == nil {
		t.Fatal("expected error when no accessibility APK asset exists")
	}
}

func TestAccessibilityDownloadChecksumFor(t *testing.T) {
	download := accessibilityDownload{APK: githubAsset{Name: "cycom-accessibility.apk"}}
	sums := []byte("deadbeef  other.apk\nABCDEF  cycom-accessibility.apk\n")
	if got := download.checksumFor(download.APK.Name, sums); got != "sha256:abcdef" {
		t.Fatalf("checksumFor = %q", got)
	}
	if got := download.checksumFor(download.APK.Name, []byte("nothing here\n")); got != "" {
		t.Fatalf("checksumFor missing = %q", got)
	}
}

func TestFetchFileVerifiesDigest(t *testing.T) {
	const body = "fake apk bytes"
	sum := sha256.Sum256([]byte(body))
	digest := "sha256:" + hex.EncodeToString(sum[:])
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(body))
	}))
	defer srv.Close()

	dest := filepath.Join(t.TempDir(), "nested", "cycom-accessibility.apk")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := fetchFile(ctx, srv.Client(), srv.URL, dest, strings.ToUpper(digest)); err != nil {
		t.Fatalf("fetch with valid digest: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != body {
		t.Fatalf("downloaded %q, err=%v", got, err)
	}

	bad := filepath.Join(t.TempDir(), "bad.apk")
	if err := fetchFile(ctx, srv.Client(), srv.URL, bad, "sha256:deadbeef"); err == nil {
		t.Fatal("expected checksum mismatch")
	}
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Fatalf("mismatched download must not be kept: %v", err)
	}
}

func TestExpectedAccessibilityDigestFromChecksums(t *testing.T) {
	const body = "fake apk bytes"
	sum := sha256.Sum256([]byte(body))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(hex.EncodeToString(sum[:]) + "  cycom-accessibility.apk\n"))
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	download := accessibilityDownload{
		APK:      githubAsset{Name: "cycom-accessibility.apk"},
		Checksum: githubAsset{BrowserDownloadURL: srv.URL},
	}
	digest, err := expectedAccessibilityDigest(ctx, srv.Client(), download)
	if err != nil {
		t.Fatal(err)
	}
	if digest != "sha256:"+hex.EncodeToString(sum[:]) {
		t.Fatalf("digest = %q", digest)
	}
}
