package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/mrhenry/web-tests/scripts/browserstack"
	"golang.org/x/sync/semaphore"
)

var tests = []string{
	"packages/core-web-tests/index-browsers.html",
	"packages/core-web-tests/index-engines.html",
	"packages/core-web-tests/qsa-browsers.html",
	"packages/core-web-tests/qsa-engines.html",
}

func main() {
	processCtx, processCancel := context.WithTimeout(context.Background(), time.Minute*20)
	defer processCancel()

	runnerCtx, runnerCancel := context.WithCancel(processCtx)
	defer runnerCancel()

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)

	doneChan := make(chan bool, 1)

	go func() {
		<-sigs
		log.Println("shutting down")
		runnerCancel()

		time.Sleep(time.Second * 30)

		processCancel()

		time.Sleep(time.Second * 10)

		select {
		case doneChan <- true:
		default:
		}
	}()

	errChan := make(chan error, 1)
	exitCode := 0
	mu := sync.Mutex{}

	go func() {
		for err := range errChan {
			log.Println(err)

			mu.Lock()
			exitCode = 1
			mu.Unlock()
		}
	}()

	run(processCtx, runnerCtx, errChan)

	go func() {
		time.Sleep(time.Second * 10)

		select {
		case doneChan <- true:
		default:
		}
	}()

	<-doneChan
	os.Exit(exitCode)
}

func run(processCtx context.Context, runnerCtx context.Context, errChan chan error) {
	doneChan := make(chan bool, 1)
	ctx, cancel := context.WithTimeout(runnerCtx, time.Minute*15)
	defer cancel()

	go func() {
		select {
		case <-runnerCtx.Done():
			time.Sleep(time.Second * 10)

			select {
			case doneChan <- true:
				// noop
				return
			default:
				// noop
				return
			}
		}
	}()

	select {
	case <-processCtx.Done():
		return
	default:
	}

	sessionName := fmt.Sprintf("Core Web – %s", time.Now().Format(time.RFC3339))
	userName := os.Getenv("BROWSERSTACK_USERNAME")
	accessKey := os.Getenv("BROWSERSTACK_ACCESS_KEY")

	client := browserstack.New(browserstack.Config{
		UserName:  userName,
		AccessKey: accessKey,
	})

	allBrowsers, err := client.ReducedBrowsers(ctx)
	if err != nil {
		errChan <- err
		return
	}

	done, err := client.OpenTunnel(processCtx)
	defer done()
	if err != nil {
		errChan <- err
		return
	}

	log.Println("tunnel ready")

	if err := client.WaitForTunnel(ctx, allBrowsers); err != nil {
		errChan <- err
		return
	}

	sema := semaphore.NewWeighted(4)

	for _, browser := range allBrowsers {
		if err := sema.Acquire(ctx, 1); err != nil {
			errChan <- err
			return
		}

		go func(b browserstack.Browser) {
			defer sema.Release(1)

			select {
			case <-runnerCtx.Done():
				return
			default:
			}

			time.Sleep(time.Second * 5)

			testErr := runTest(ctx, client, b, sessionName)
			if testErr != nil {
				time.Sleep(time.Second * 2)
				log.Printf("Retrying '%s' (1)", b.ResultKey())
				err1 := runTest(ctx, client, b, sessionName)
				if err1 != nil {
					log.Printf("After retries '%s' failed 2 out of 2 times", b.ResultKey())
					errChan <- testErr
					return
				}

				time.Sleep(time.Second * 2)
				log.Printf("Retrying '%s' (2)", b.ResultKey())
				err2 := runTest(ctx, client, b, sessionName)
				if err2 != nil {
					log.Printf("After retries '%s' failed 2 out of 3 times", b.ResultKey())
					errChan <- testErr
					return
				}

				log.Printf("After retries '%s' failed 1 out of 3 times", b.ResultKey())
				return
			}
		}(browser)
	}

	go func() {
		// Wait for all
		if err := sema.Acquire(ctx, 4); err != nil {
			errChan <- err
			return
		}

		err = done()
		if err != nil {
			errChan <- err
		}

		select {
		case doneChan <- true:
			// noop
		default:
			// noop
		}
	}()

	<-doneChan
}

func runTest(parentCtx context.Context, client *browserstack.Client, browser browserstack.Browser, sessionName string) error {
	ctx, cancel := context.WithTimeout(parentCtx, time.Minute*15)
	defer cancel()

	in := make(chan browserstack.Test, len(tests))
	out := make(chan browserstack.Test, len(tests))

	for _, test := range tests {
		in <- browserstack.Test{
			Path: test,
		}
	}
	close(in)

	err := client.RunTest(ctx, browser, sessionName, in, out)
	if err != nil {
		return err
	}

	testResults := []browserstack.Test{}
	for i := 0; i < len(tests); i++ {
		testResults = append(testResults, <-out)
	}

	for _, testResult := range testResults {
		if !testResult.Success() {
			return fmt.Errorf("Test %s failed - %s", testResult.Path, browser.ResultKey())
		}
	}

	return nil
}
