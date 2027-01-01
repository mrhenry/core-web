package browserstack

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestCapabilitiesAreW3COnly guards against the JSON Wire Protocol:
// desiredCapabilities must never appear.
func TestCapabilitiesAreW3COnly(t *testing.T) {
	caps := Capabilities{
		BStack: map[string]any{"sessionName": "test", "local": true},
		Standard: map[string]any{
			"browserName":    "chrome",
			"browserVersion": "32.0",
		},
	}

	encoded, err := caps.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}

	got := string(encoded)
	t.Log(got)

	for _, forbidden := range []string{"desiredCapabilities", "requiredCapabilities"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("capabilities contain %q, which BrowserStack retires in December 2026", forbidden)
		}
	}

	for _, required := range []string{`"capabilities"`, `"alwaysMatch"`, `"firstMatch"`} {
		if !strings.Contains(got, required) {
			t.Errorf("capabilities are missing %s", required)
		}
	}
}

// TestCapabilitiesForDesktopPlatform proves a pinned platform is sent in
// bstack:options, and none when unset.
func TestCapabilitiesForDesktopPlatform(t *testing.T) {
	pinned := alwaysMatch(t, CapabilitiesFor(
		Browser{Browser: "ie", BrowserVersion: "10.0", OS: "Windows", OSVersion: "7"},
		"session", "",
	))

	bstack, _ := pinned["bstack:options"].(map[string]any)
	if bstack["os"] != "Windows" || bstack["osVersion"] != "7" {
		t.Errorf("bstack:options = %v, want os=Windows osVersion=7", bstack)
	}

	unpinned := alwaysMatch(t, CapabilitiesFor(
		Browser{Browser: "ie", BrowserVersion: "10.0"},
		"session", "",
	))

	options, _ := unpinned["bstack:options"].(map[string]any)
	if _, ok := options["os"]; ok {
		t.Error("os must not be sent when no platform is set")
	}

	if _, ok := options["osVersion"]; ok {
		t.Error("osVersion must not be sent when no platform is set")
	}
}

// TestCapabilitiesForEdgeDoNotRequestLegacySelenium proves Edge uses the same
// W3C path as every other browser; requesting Selenium 3 makes Edge 16 hang or
// answer in the retired JSON Wire Protocol shape.
func TestCapabilitiesForEdgeDoNotRequestLegacySelenium(t *testing.T) {
	always := alwaysMatch(t, CapabilitiesFor(
		Browser{Browser: "edge", BrowserVersion: "16.0"},
		"session", "",
	))

	options, _ := always["bstack:options"].(map[string]any)
	if _, ok := options["seleniumVersion"]; ok {
		t.Errorf("bstack:options = %v, must not request legacy Selenium", options)
	}
}

// TestCapabilitiesForEdge16SkipNetworkLogs proves Edge 16 does not request
// network logs, which break its session startup on some BrowserStack machines.
func TestCapabilitiesForEdge16SkipNetworkLogs(t *testing.T) {
	always := alwaysMatch(t, CapabilitiesFor(
		Browser{Browser: "edge", BrowserVersion: "16.0"},
		"session", "",
	))

	options, _ := always["bstack:options"].(map[string]any)
	if _, ok := options["networkLogs"]; ok {
		t.Errorf("bstack:options = %v, must not request network logs for Edge 16", options)
	}
}

// TestCapabilitiesEnableSessionLogs proves every session records what a failure
// report reads back: the browser console, the network traffic and the session
// log itself.
func TestCapabilitiesEnableSessionLogs(t *testing.T) {
	bstack, _ := alwaysMatch(t, CapabilitiesFor(
		Browser{Browser: "chrome", BrowserVersion: "100.0"},
		"session", "",
	))["bstack:options"].(map[string]any)

	if bstack == nil {
		t.Fatal("bstack:options missing")
	}

	if got := bstack["consoleLogs"]; got != "warnings" {
		t.Errorf("consoleLogs = %v, want warnings so both reported levels are captured", got)
	}

	if got := bstack["networkLogs"]; got != true {
		t.Errorf("networkLogs = %v, want true", got)
	}

	if got := bstack["debug"]; got != true {
		t.Errorf("debug = %v, want true so the session log is kept", got)
	}

	if got := bstack["video"]; got != true {
		t.Errorf("video = %v, want true", got)
	}
}

// alwaysMatch parses the capabilities body and returns the W3C alwaysMatch
// object.
func alwaysMatch(t *testing.T, caps Capabilities) map[string]any {
	t.Helper()

	encoded, err := caps.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}

	var body struct {
		Capabilities struct {
			AlwaysMatch map[string]any `json:"alwaysMatch"`
		} `json:"capabilities"`
	}

	if err := json.Unmarshal(encoded, &body); err != nil {
		t.Fatal(err)
	}

	return body.Capabilities.AlwaysMatch
}

// TestMobileCapabilities proves real device sessions use W3C standard and
// BrowserStack vendor capabilities only, with no Appium capabilities.
func TestMobileCapabilities(t *testing.T) {
	caps := CapabilitiesFor(
		Browser{OS: "ios", OSVersion: "13", Browser: "iphone", Device: "iPhone 11", RealMobile: true},
		"session", "tunnel-id",
	)

	match := alwaysMatch(t, caps)

	// The browser name must be a browser at the W3C top level, not a device
	// alias in bstack:options.
	if got := match["browserName"]; got != "safari" {
		t.Errorf("browserName = %v, want safari at the W3C top level", got)
	}

	if got := match["platformName"]; got != "ios" {
		t.Errorf("platformName = %v, want ios", got)
	}

	// W3C standard capabilities may sit at the top level; nothing may carry an
	// Appium prefix.
	for key := range match {
		if strings.HasPrefix(key, "appium:") {
			t.Errorf("capabilities should not contain Appium key %q", key)
		}
	}

	bstack, _ := match["bstack:options"].(map[string]any)
	if bstack == nil {
		t.Fatal("bstack:options missing")
	}

	if _, ok := bstack["browserName"]; ok {
		t.Error("browserName must not be nested in bstack:options")
	}

	for _, key := range []string{"deviceName", "osVersion"} {
		if _, ok := bstack[key]; !ok {
			t.Errorf("bstack:options missing %q", key)
		}
	}

	if bstack["realMobile"] != true || bstack["deviceName"] != "iPhone 11" || bstack["osVersion"] != "13" {
		t.Errorf("bstack:options = %v, want the device selection fields", bstack)
	}
}

// TestMobileBrowserNameMapping covers the device-alias to browser translation.
func TestMobileBrowserNameMapping(t *testing.T) {
	cases := map[string]string{
		"iphone":  "safari",
		"iPad":    "safari",
		"ios":     "safari",
		"android": "chrome",
		"safari":  "safari",
		"chrome":  "chrome",
	}

	for browser, want := range cases {
		if got := mobileBrowserName(Browser{Browser: browser}); got != want {
			t.Errorf("mobileBrowserName(%q) = %q, want %q", browser, got, want)
		}
	}
}

// TestMobileCapabilitiesForAndroid proves Android devices request Chrome, the
// default browser the alias stands for.
func TestMobileCapabilitiesForAndroid(t *testing.T) {
	caps := CapabilitiesFor(
		Browser{OS: "android", OSVersion: "13.0", Browser: "android", Device: "Google Pixel 7", RealMobile: true},
		"session", "",
	)

	match := alwaysMatch(t, caps)

	if got := match["browserName"]; got != "chrome" {
		t.Errorf("browserName = %v, want chrome", got)
	}

	if got := match["platformName"]; got != "android" {
		t.Errorf("platformName = %v, want android", got)
	}
}
