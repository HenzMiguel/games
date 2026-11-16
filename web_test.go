package pong

// Tests for the PWA payload served from web/. They guard packaging rather than
// behaviour: a manifest that points at a missing icon, or a page that never
// registers the service worker, breaks installation without breaking the game,
// so nothing else would notice.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type manifest struct {
	Name        string `json:"name"`
	ShortName   string `json:"short_name"`
	StartURL    string `json:"start_url"`
	Display     string `json:"display"`
	ThemeColor  string `json:"theme_color"`
	Orientation string `json:"orientation"`
	Icons       []struct {
		Src     string `json:"src"`
		Sizes   string `json:"sizes"`
		Type    string `json:"type"`
		Purpose string `json:"purpose"`
	} `json:"icons"`
}

func readManifest(t *testing.T) manifest {
	t.Helper()

	raw, err := os.ReadFile(filepath.Join("web", "manifest.webmanifest"))
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var m manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("parse manifest: %v", err)
	}
	return m
}

func TestManifestIconsExist(t *testing.T) {
	m := readManifest(t)

	for _, want := range []struct{ field, got string }{
		{"name", m.Name},
		{"short_name", m.ShortName},
		{"start_url", m.StartURL},
		{"theme_color", m.ThemeColor},
	} {
		if want.got == "" {
			t.Errorf("manifest: %s is empty", want.field)
		}
	}
	if m.Display != "standalone" {
		t.Errorf("manifest: display = %q, want standalone", m.Display)
	}

	if len(m.Icons) == 0 {
		t.Fatal("manifest: no icons")
	}
	sizes := map[string]bool{}
	maskable := false
	for _, icon := range m.Icons {
		// Icons are absolute URLs from the site root; map back to web/.
		path := filepath.Join("web", strings.TrimPrefix(icon.Src, "/"))
		if _, err := os.Stat(path); err != nil {
			t.Errorf("icon %s: %v", icon.Src, err)
		}
		if icon.Type != "image/png" {
			t.Errorf("icon %s: type = %q, want image/png", icon.Src, icon.Type)
		}
		sizes[icon.Sizes] = true
		if icon.Purpose == "maskable" {
			maskable = true
		}
	}
	// Chrome refuses to install without a 192 and a 512 icon.
	for _, want := range []string{"192x192", "512x512"} {
		if !sizes[want] {
			t.Errorf("manifest: no %s icon", want)
		}
	}
	if !maskable {
		t.Error("manifest: no maskable icon (Android adaptive launchers need one)")
	}
}

func TestIndexRegistersPWA(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("web", "index.html"))
	if err != nil {
		t.Fatalf("read index: %v", err)
	}
	index := string(raw)

	for _, want := range []string{
		`rel="manifest"`,
		`name="theme-color"`,
		`rel="apple-touch-icon"`,
		`apple-mobile-web-app-capable`,
		`touch-action: none`, // drag must not scroll the page
		`serviceWorker.register`,
		`viewport-fit=cover`,
	} {
		if !strings.Contains(index, want) {
			t.Errorf("index.html: missing %s", want)
		}
	}
}

func TestServiceWorkerCachesAppShell(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("web", "sw.js"))
	if err != nil {
		t.Fatalf("read service worker: %v", err)
	}
	sw := string(raw)

	for _, want := range []string{
		"/index.html",
		"/manifest.webmanifest",
		"/pong.wasm",
		"/wasm_exec.js",
		"/api/offer", // must be left uncached
	} {
		if !strings.Contains(sw, want) {
			t.Errorf("sw.js: does not mention %s", want)
		}
	}
}
