package browserstack

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"strconv"
	"strings"
	"time"

	"github.com/mrhenry/web-tests/scripts/browserua"
)

type Browser struct {
	Browser        string               `json:"browser"`
	BrowserVersion string               `json:"browser_version"`
	Device         string               `json:"device"`
	OS             string               `json:"os"`
	OSVersion      string               `json:"os_version"`
	RealMobile     bool                 `json:"real_mobile"`
	RealBrowser    *browserua.UserAgent `json:"0"`
}

// Capabilities are W3C WebDriver capabilities for one BrowserStack session.
// Every key is a W3C standard capability or carries a vendor prefix.
type Capabilities struct {
	// BStack holds bstack:options.
	BStack map[string]any
	// Standard holds W3C and Appium capabilities.
	Standard map[string]any
}

// MarshalJSON renders the W3C session request body, the only shape
// BrowserStack accepts once the legacy protocol is retired.
func (c Capabilities) MarshalJSON() ([]byte, error) {
	alwaysMatch := map[string]any{}
	for k, v := range c.Standard {
		alwaysMatch[k] = v
	}

	if len(c.BStack) > 0 {
		alwaysMatch["bstack:options"] = c.BStack
	}

	return json.Marshal(map[string]any{
		"capabilities": map[string]any{
			"alwaysMatch": alwaysMatch,
			"firstMatch":  []map[string]any{{}},
		},
	})
}

// CapabilitiesFor builds the W3C capabilities for a BrowserStack browser.
//
// Desktop browsers use browserName/browserVersion, plus os/osVersion when set.
// Real devices are keyed by os/os_version: the device fixes the OS. No Appium
// capability is sent, so BrowserStack picks a compatible version and driver.
// localIdentifier is only sent when non-empty.
func CapabilitiesFor(b Browser, sessionName, localIdentifier string) Capabilities {
	caps := Capabilities{
		BStack: map[string]any{
			"sessionName": sessionName,
			"projectName": ProjectName,
			"local":       true,
			"video":       true,
			"debug":       true,
			// Warnings as well as errors: the failure report shows both levels.
			"consoleLogs": "warnings",
			// Stops a session whose client has gone away from holding a
			// parallel slot. Kept above navigateTimeout.
			"idleTimeout": 300,
		},
		Standard: map[string]any{},
	}

	if localIdentifier != "" {
		caps.BStack["localIdentifier"] = localIdentifier
	}

	// Network logging breaks Edge 16 session startup on some BrowserStack machines.
	if !(strings.EqualFold(b.Browser, "edge") && b.BrowserVersion == "16.0") {
		caps.BStack["networkLogs"] = true
	}

	// Desktop browsers are keyed by browser/browser_version.
	if b.Device == "" {
		if b.Browser != "" {
			caps.Standard["browserName"] = b.Browser
		}

		if b.BrowserVersion != "" {
			caps.Standard["browserVersion"] = b.BrowserVersion
		}

		if b.OS != "" {
			caps.BStack["os"] = b.OS
		}

		if b.OSVersion != "" {
			caps.BStack["osVersion"] = b.OSVersion
		}

		return caps
	}

	// browserName's value must be a browser ("safari"), not a device alias.
	caps.Standard["browserName"] = mobileBrowserName(b)
	caps.Standard["platformName"] = strings.ToLower(b.OS)
	caps.BStack["deviceName"] = b.Device
	caps.BStack["osVersion"] = b.OSVersion
	caps.BStack["realMobile"] = true

	return caps
}

// mobileBrowserName maps a device alias from the REST list ("iphone", "ipad",
// "android") onto the W3C browser name BrowserStack runs on it.
func mobileBrowserName(b Browser) string {
	switch strings.ToLower(b.Browser) {
	case "iphone", "ipad", "ios":
		return "safari"
	case "android":
		return "chrome"
	default:
		return b.Browser
	}
}

type BrowsersByTestSpeed []Browser

func (x BrowsersByTestSpeed) Len() int      { return len(x) }
func (x BrowsersByTestSpeed) Swap(i, j int) { x[i], x[j] = x[j], x[i] }

func (x BrowsersByTestSpeed) Less(i, j int) bool {
	if x[i].Device != "" && x[j].Device == "" {
		return true
	}

	if x[i].RealMobile && !x[j].RealMobile {
		return true
	}

	if x[i].BrowserVersion != "" && x[j].BrowserVersion != "" && x[i].Browser == x[j].Browser {
		majorI := strings.Split(x[i].BrowserVersion, ".")[0]
		majorJ := strings.Split(x[j].BrowserVersion, ".")[0]

		majorIInt, _ := strconv.ParseInt(majorI, 10, 64)
		majorJInt, _ := strconv.ParseInt(majorJ, 10, 64)

		return majorIInt < majorJInt
	}

	if x[i].OSVersion != "" && x[j].OSVersion != "" && x[i].OS == x[j].OS {
		majorI := strings.Split(x[i].OSVersion, ".")[0]
		majorJ := strings.Split(x[j].OSVersion, ".")[0]

		majorIInt, _ := strconv.ParseInt(majorI, 10, 64)
		majorJInt, _ := strconv.ParseInt(majorJ, 10, 64)

		return majorIInt < majorJInt
	}

	return false
}

func (x Browser) ResultKey() string {
	if x.Device != "" {
		return fmt.Sprintf("%s/%s", x.OS, x.OSVersion)
	}

	return fmt.Sprintf("%s/%s", x.Browser, x.BrowserVersion)
}

func (x *Client) ReducedBrowsers(ctx context.Context) ([]Browser, error) {
	browsers, err := x.Browsers(ctx)
	if err != nil {
		return nil, err
	}

	browsers = preferWindowsPlatform(browsers)

	rand.Seed(time.Now().UnixNano())
	rand.Shuffle(len(browsers), func(i, j int) {
		browsers[i], browsers[j] = browsers[j], browsers[i]
	})

	browsersMap := map[string]Browser{}

	for _, b := range browsers {
		if b.BrowserVersion == "insider preview" {
			continue // not an official release
		}

		if strings.Contains(strings.ToLower(b.BrowserVersion), "beta") {
			continue // not an official release
		}

		if strings.Contains(strings.ToLower(b.OSVersion), "beta") {
			continue // not an official release
		}

		if strings.Contains(strings.ToLower(b.OS), "android") {
			continue // android can't be tested with Browserstack
		}

		if strings.Contains(strings.ToLower(b.Browser), "android") {
			continue // android can't be tested with Browserstack
		}

		if b.Browser == "edge" {
			parts := strings.Split(b.BrowserVersion, ".")
			if len(parts) > 0 {
				v, err := strconv.ParseInt(parts[0], 10, 64)
				if err == nil && v >= 79 {
					continue // Edge >= 79 is just Chrome
				}
			}
		}

		raw := b
		key, b := browserForReducedSet(raw)
		if isDesktopChromeOrFirefox(raw) && strings.EqualFold(raw.OS, "Windows") {
			b.OS = raw.OS
			b.OSVersion = raw.OSVersion
		}
		if strings.HasPrefix(key, "ios/") {
			b.RealMobile = true
		}

		// Definitely not
		switch key {
		case "ie/6.0":
			continue // too old
		case "ie/7.0":
			continue // too old
		case "firefox/3.6":
			continue // broken
		case "safari/6.2":
			continue // seemingly broken in browserstack
		case "safari/6.0":
			continue // seemingly broken in browserstack
		case "safari/5.1":
			continue // seemingly broken in browserstack
		case "safari/7.1":
			continue // old Safari on macOS does not route local testing
		case "safari/8.0":
			continue // old Safari on macOS does not route local testing
		case "safari/9.1":
			continue // old Safari on macOS does not route local testing
		case "safari/10.1":
			continue // old Safari on macOS does not route local testing
		default:
		}

		// Currently only these
		switch key {
		case "ie/11.0":
			fallthrough
		case "safari/9.1":
			fallthrough
		case "safari/12.1":
			fallthrough
		case "edge/17.0":
			fallthrough
		case "edge/18.0":
			fallthrough
		case "chrome/41.0":
			fallthrough
		case "chrome/43.0":
			fallthrough
		case "chrome/44.0":
			fallthrough
		case "chrome/45.0":
			fallthrough
		case "chrome/56.0":
			fallthrough
		case "chrome/57.0":
			fallthrough
		case "chrome/63.0":
			fallthrough
		case "chrome/64.0":
			fallthrough
		case "chrome/65.0":
			fallthrough
		case "chrome/73.0":
			fallthrough
		case "chrome/79.0":
			browsersMap[key] = b
			continue
		default:
		}

		switch b.Browser {
		case "safari":
			fallthrough
		case "chrome":
			fallthrough
		case "firefox":
			latestKey := fmt.Sprintf("%s_latest", b.Browser)
			if latest, ok := browsersMap[latestKey]; ok {
				var aMajor int64
				var aMinor int64
				var bMajor int64
				var bMinor int64

				{
					parts := strings.Split(latest.BrowserVersion, ".")
					if len(parts) > 1 {
						aMajor, err = strconv.ParseInt(parts[0], 10, 64)
						if err != nil {
							continue
						}

						aMinor, err = strconv.ParseInt(parts[0], 10, 64)
						if err != nil {
							continue
						}
					}
				}

				{
					parts := strings.Split(b.BrowserVersion, ".")
					if len(parts) > 1 {
						bMajor, err = strconv.ParseInt(parts[0], 10, 64)
						if err != nil {
							continue
						}

						bMinor, err = strconv.ParseInt(parts[0], 10, 64)
						if err != nil {
							continue
						}
					}
				}

				if aMajor > bMajor {
					continue
				} else if aMajor < bMajor {
					browsersMap[latestKey] = b
					continue
				}

				if aMinor > bMinor {
					continue
				} else if aMinor < bMinor {
					browsersMap[latestKey] = b
					continue
				}

			} else {
				browsersMap[latestKey] = b
				continue
			}
		}
	}

	out := []Browser{}
	for _, b := range browsersMap {
		out = append(out, b)
	}

	return out, nil
}

func isDesktopChromeOrFirefox(b Browser) bool {
	if b.Device != "" {
		return false
	}

	return strings.EqualFold(b.Browser, "chrome") || strings.EqualFold(b.Browser, "firefox")
}

func windowsVersionRank(v string) int {
	switch v {
	case "10":
		return 50
	case "11":
		return 40
	case "8.1":
		return 30
	case "8":
		return 20
	case "7":
		return 10
	default:
		return 0
	}
}

// preferWindowsPlatform replaces rows for desktop Chrome and Firefox with a
// Windows row when one is offered. Old macOS images do not route local testing.
func preferWindowsPlatform(browsers []Browser) []Browser {
	best := map[string]Browser{}
	rank := map[string]int{}

	for _, b := range browsers {
		if !isDesktopChromeOrFirefox(b) || !strings.EqualFold(b.OS, "Windows") {
			continue
		}

		key := b.Browser + "/" + b.BrowserVersion
		r := windowsVersionRank(b.OSVersion)
		if existing, ok := rank[key]; !ok || r > existing {
			rank[key] = r
			best[key] = b
		}
	}

	out := make([]Browser, 0, len(browsers))
	seen := map[string]bool{}

	for _, b := range browsers {
		if isDesktopChromeOrFirefox(b) {
			key := b.Browser + "/" + b.BrowserVersion
			if chosen, ok := best[key]; ok {
				if seen[key] {
					continue
				}

				seen[key] = true
				out = append(out, chosen)
				continue
			}
		}

		out = append(out, b)
	}

	return out
}

func browserForReducedSet(b Browser) (string, Browser) {
	if b.Device != "" {
		bb := Browser{
			Device:         b.Device,
			Browser:        b.Browser,
			BrowserVersion: b.BrowserVersion,
			OS:             b.OS,
			OSVersion:      b.OSVersion,
			RealMobile:     b.RealMobile,
		}

		return bb.ResultKey(), bb
	}

	bb := Browser{
		Browser:        b.Browser,
		BrowserVersion: b.BrowserVersion,
	}

	return bb.ResultKey(), bb
}
