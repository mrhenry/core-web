package browserstack

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type Test struct {
	Path      string
	UserAgent string

	didRun  bool
	success bool

	err error

	start time.Time
	end   time.Time
}

func (x Test) Err() error {
	return x.err
}

func (x Test) DidRun() bool {
	return x.didRun
}

func (x Test) Success() bool {
	return x.success
}

func (x Test) Duration() time.Duration {
	return x.end.Sub(x.start)
}

const (
	sessionStartAttempts = 3
	sessionStartTimeout  = 4 * time.Minute
	sessionStartPause    = 15 * time.Second
	sessionDeleteTimeout = 30 * time.Second
)

func dialWithRetry(parentCtx context.Context, client *Client, browser Browser, sessionName string) (Driver, error) {
	var lastErr error

	for attempt := 1; attempt <= sessionStartAttempts; attempt++ {
		ctx, cancel := context.WithTimeout(parentCtx, sessionStartTimeout)
		driver, err := client.Dial(ctx, browser, sessionName)
		cancel()

		if err == nil {
			return driver, nil
		}

		lastErr = err
		if !IsSessionStartFailure(err) {
			return nil, err
		}

		if attempt == sessionStartAttempts {
			break
		}

		select {
		case <-parentCtx.Done():
			return nil, lastErr
		case <-time.After(sessionStartPause):
		}
	}

	return nil, lastErr
}

func deleteSession(driver Driver) {
	if driver == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), sessionDeleteTimeout)
	defer cancel()

	if err := driver.Delete(ctx); err != nil {
		log.Printf("deleting session: %v", err)
	}
}

func (x *Client) RunTest(parentCtx context.Context, browser Browser, sessionName string, in chan Test, out chan Test) error {
	select {
	case <-parentCtx.Done():
		return parentCtx.Err()
	default:
	}

	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	mu := &sync.RWMutex{}
	respMap := map[string][]byte{}
	uaStrings := []string{}

	handler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.RLock()
		b, ok := respMap[strings.TrimPrefix(req.URL.Path, "/")]
		mu.RUnlock()

		if ok {
			mu.Lock()
			if strings.Contains(req.Header.Get("Accept"), "text/html") {
				uaStrings = append(uaStrings, req.UserAgent())
				uaStrings = uniqueStringSlice(uaStrings)
			} else if strings.Contains(req.UserAgent(), "Trident/4.0") {
				uaStrings = append(uaStrings, req.UserAgent())
				uaStrings = uniqueStringSlice(uaStrings)
			}
			mu.Unlock()

			w.Header().Set("Content-Type", "text/html; charset=UTF-8")

			w.WriteHeader(http.StatusOK)
			w.Write(b)
			return
		}

		pwd, err := os.Getwd()
		if err != nil {
			http.Error(w, http.StatusText(http.StatusNotFound), http.StatusNotFound)
			return
		}

		absPath, err := filepath.Abs(strings.TrimPrefix(req.URL.Path, "/"))
		if err != nil {
			http.Error(w, http.StatusText(http.StatusNotFound), http.StatusNotFound)
			return
		}

		if !strings.HasPrefix(absPath, pwd) {
			http.Error(w, http.StatusText(http.StatusNotFound), http.StatusNotFound)
			return
		}

		f, err := os.Open(absPath)
		if err != nil {
			http.Error(w, http.StatusText(http.StatusNotFound), http.StatusNotFound)
			return
		}

		defer f.Close()

		if strings.HasSuffix(absPath, ".js") {
			w.Header().Set("Content-Type", "text/javascript; charset=UTF-8")
		} else if strings.HasSuffix(absPath, ".css") {
			w.Header().Set("Content-Type", "text/css; charset=UTF-8")
		}

		io.Copy(w, f)
	})

	port, err := newTestServer(ctx, handler)
	if err != nil {
		return err
	}

	driver, err := dialWithRetry(ctx, x, browser, sessionName)
	if err != nil {
		return err
	}

	defer deleteSession(driver)

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case test, ok := <-in:
			if !ok {
				return nil
			}

			b, err := os.ReadFile(strings.TrimPrefix(test.Path, "./"))
			if err != nil {
				test.start = time.Now()
				test.end = test.start
				test.err = err
				logTestResult(browser, test)
				sendResult(ctx, out, test)
				continue
			}

			mu.Lock()
			respMap[strings.TrimPrefix(test.Path, "./")] = b
			mu.Unlock()

			result := runTest(ctx, driver, port, test)

			mu.RLock()
			if len(uaStrings) > 0 {
				result.UserAgent = uaStrings[0]
			}
			mu.RUnlock()

			logTestResult(browser, result)

			if !sendResult(ctx, out, result) {
				return ctx.Err()
			}
		}
	}
}

func logTestResult(browser Browser, result Test) {
	if result.Success() {
		log.Printf("%s - %s - passed (%s)", browser.ResultKey(), result.Path, result.Duration())
		return
	}

	log.Printf("%s - %s - failed (%s): %v", browser.ResultKey(), result.Path, result.Duration(), result.Err())
}

func sendResult(ctx context.Context, out chan Test, result Test) bool {
	select {
	case out <- result:
		return true
	case <-ctx.Done():
		return false
	}
}

func runTest(ctx context.Context, driver Driver, port int, test Test) (result Test) {
	result = test
	result.start = time.Now()
	defer func() {
		result.end = time.Now()
	}()

	err := driver.Navigate(ctx, fmt.Sprintf("http://bs-local.com:%d/%s", port, strings.TrimPrefix(test.Path, "./")))
	if err != nil {
		result.err = err
		return result
	}

	// First check if the page loaded and has our content before waiting for async tests
	err = waitForBool(driver, ctx, `return (typeof window.testLoaded !== "undefined");`, 60*time.Second, time.Second)
	if err != nil {
		result.err = err
		return result
	}

	loaded, err := getBool(driver, ctx, `return window.testLoaded;`)
	if err != nil {
		result.err = err
		return result
	}

	if !loaded {
		result.err = errors.New("test page not loaded")
		return result
	}

	result.didRun = true

	err = waitForBool(driver, ctx, `return (typeof window.testSuccess !== "undefined");`, 60*time.Second, time.Second)
	if err != nil {
		result.err = err
		return result
	}

	ok, err := getBool(driver, ctx, `return window.testSuccess;`)
	if err != nil {
		result.err = err
		return result
	}

	result.success = ok
	if !ok {
		result.err = errors.New("test failed")
	}

	return result
}

func getBool(driver Driver, ctx context.Context, script string) (bool, error) {
	v, err := driver.ExecuteScript(ctx, script, nil)
	if err != nil {
		return false, err
	}

	if v == nil {
		return false, nil
	}

	if vv, ok := v.(bool); ok {
		return vv, nil
	}

	return false, nil
}

func waitForBool(driver Driver, ctx context.Context, script string, timeout, interval time.Duration) error {
	deadline := time.Now().Add(timeout)

	for {
		v, err := driver.ExecuteScript(ctx, script, nil)
		if err != nil {
			return err
		}

		if ok, _ := v.(bool); ok {
			return nil
		}

		if time.Now().After(deadline) {
			return errors.New("timed out waiting for test result")
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
}

func uniqueStringSlice(s []string) []string {
	track := make(map[string]bool, len(s))
	unique := make([]string, 0, len(s))
	for _, elem := range s {
		if elem == "" {
			continue
		}

		if _, ok := track[elem]; !ok {
			unique = append(unique, elem)
			track[elem] = true
		}
	}

	sort.Strings(unique)

	return unique
}
