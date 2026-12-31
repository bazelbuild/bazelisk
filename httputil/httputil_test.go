package httputil

import (
	"compress/flate"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	homedir "github.com/mitchellh/go-homedir"

	"github.com/bazelbuild/bazelisk/config"
)

var (
	seed = time.Now()
)

type fakeClock struct {
	now          time.Time
	SleepPeriods []time.Duration
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: seed}
}

func (fc *fakeClock) Sleep(d time.Duration) {
	fc.now = fc.now.Add(d)
	fc.SleepPeriods = append(fc.SleepPeriods, d)
}

func (fc *fakeClock) Now() time.Time {
	return fc.now
}

func (fc *fakeClock) TimesSlept() int {
	return len(fc.SleepPeriods)
}

func setUp() (*FakeTransport, *fakeClock) {
	transport := NewFakeTransport()
	DefaultTransport = transport

	clock := newFakeClock()
	RetryClock = clock
	return transport, clock
}

func setUpAllFailures(url string, status, retries int, headers map[string]string) (*FakeTransport, *fakeClock) {
	MaxRetries = retries

	transport, clock := setUp()
	for i := 0; i <= retries; i++ {
		transport.AddResponse(url, status, "", headers)
	}
	return transport, clock
}

func TestTryFindNetrcFileCredsUsesConfiguredNETRC(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "credentials")
	if err := os.WriteFile(file, []byte("machine example.com login configured password secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".netrc"), []byte("machine example.com login default password secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	homedir.Reset()
	t.Cleanup(homedir.Reset)

	got, err := tryFindNetrcFileCreds("example.com", config.Static(map[string]string{"NETRC": file}))
	if err != nil {
		t.Fatalf("tryFindNetrcFileCreds returned an error: %v", err)
	}
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("configured:secret"))
	if got != want {
		t.Fatalf("tryFindNetrcFileCreds() = %q, want %q", got, want)
	}
}

func TestTryFindNetrcFileCredsFallsBackToDefaultFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".netrc"), []byte("machine example.com login default password secret\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	homedir.Reset()
	t.Cleanup(homedir.Reset)

	for _, cfg := range []config.Config{config.Null(), config.Static(map[string]string{"NETRC": ""})} {
		got, err := tryFindNetrcFileCreds("example.com", cfg)
		if err != nil {
			t.Fatalf("tryFindNetrcFileCreds returned an error: %v", err)
		}
		want := "Basic " + base64.StdEncoding.EncodeToString([]byte("default:secret"))
		if got != want {
			t.Fatalf("tryFindNetrcFileCreds() = %q, want %q", got, want)
		}
	}
}

func TestTryFindNetrcFileCredsIgnoresMissingDefaultFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	homedir.Reset()
	t.Cleanup(homedir.Reset)

	got, err := tryFindNetrcFileCreds("example.com", config.Null())
	if err != nil {
		t.Fatalf("tryFindNetrcFileCreds returned an error: %v", err)
	}
	if got != "" {
		t.Fatalf("tryFindNetrcFileCreds() = %q, want empty credentials", got)
	}
}

func TestTryFindNetrcFileCredsReturnsErrorForMissingConfiguredFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "credentials")
	_, err := tryFindNetrcFileCreds("example.com", config.Static(map[string]string{"NETRC": file}))
	if err == nil {
		t.Fatal("expected an error for missing configured netrc file")
	}
}

func TestTryFindNetrcFileCredsReturnsErrorForMalformedConfiguredFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "credentials")
	if err := os.WriteFile(file, []byte("invalid\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := tryFindNetrcFileCreds("example.com", config.Static(map[string]string{"NETRC": file}))
	if err == nil {
		t.Fatal("expected an error for malformed configured netrc file")
	}
}

func TestTryFindNetrcFileCredsReturnsErrorForMalformedDefaultFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".netrc"), []byte("invalid\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	homedir.Reset()
	t.Cleanup(homedir.Reset)

	_, err := tryFindNetrcFileCreds("example.com", config.Null())
	if err == nil {
		t.Fatal("expected an error for malformed default netrc file")
	}
}

func TestTryFindNetrcFileCredsSkipsEmptyCredentials(t *testing.T) {
	file := filepath.Join(t.TempDir(), "credentials")
	if err := os.WriteFile(file, []byte("machine example.com\n"), 0600); err != nil {
		t.Fatal(err)
	}

	got, err := tryFindNetrcFileCreds("example.com", config.Static(map[string]string{"NETRC": file}))
	if err != nil {
		t.Fatalf("tryFindNetrcFileCreds returned an error: %v", err)
	}
	if got != "" {
		t.Fatalf("tryFindNetrcFileCreds() = %q, want empty credentials", got)
	}
}

func TestSuccessOnFirstTry(t *testing.T) {
	transport, _ := setUp()

	url := "http://foo"
	want := "the_body"
	transport.AddResponse(url, 200, want, nil)
	body, _, err := ReadRemoteFile(url, "")

	if err != nil {
		t.Fatalf("Unexpected error %v", err)
	}

	got := string(body)
	if got != want {
		t.Fatalf("Expected body %q, but got %q", want, got)
	}
}

func TestSuccessOnRetry(t *testing.T) {
	transport, clock := setUp()

	url := "http://foo"
	want := "the_body"
	transport.AddResponse(url, 503, "", nil)
	transport.AddResponse(url, 200, want, nil)
	body, _, err := ReadRemoteFile(url, "")

	if err != nil {
		t.Fatalf("Unexpected error %v", err)
	}

	got := string(body)
	if got != want {
		t.Fatalf("Expected body %q, but got %q", want, got)
	}

	if clock.TimesSlept() != 1 {
		t.Fatalf("Expected a single retry, not %d", clock.TimesSlept())
	}
}

func TestSuccessOnRetryNonHTTPError(t *testing.T) {
	transport, clock := setUp()

	url := "http://foo"
	want := "the_body"
	transport.AddError(url, errors.New("boom"))
	transport.AddResponse(url, 200, want, nil)
	body, _, err := ReadRemoteFile(url, "")

	if err != nil {
		t.Fatalf("Unexpected error %v", err)
	}

	got := string(body)
	if got != want {
		t.Fatalf("Expected body %q, but got %q", want, got)
	}

	if clock.TimesSlept() != 1 {
		t.Fatalf("Expected a single retry, not %d", clock.TimesSlept())
	}
}

func TestAllTriesFail(t *testing.T) {
	MaxRequestDuration = 100 * time.Second

	url := "http://bar"
	retries := 5
	_, clock := setUpAllFailures(url, 502, retries, nil)

	_, _, err := ReadRemoteFile(url, "")
	if err == nil {
		t.Fatal("Expected request to fail with code 502")
	}

	reason := err.Error()
	expected := "could not fetch http://bar: unable to complete request to http://bar after 5 retries. Most recent failure: HTTP 502"
	if reason != expected {
		t.Fatalf("Expected request to fail with %q, but got %q", expected, reason)
	}

	if clock.TimesSlept() != retries {
		t.Fatalf("Expected %d retries, but got %d", retries, clock.TimesSlept())
	}
}

func TestShouldObeyRetryHeaders(t *testing.T) {
	MaxRequestDuration = time.Hour * 24

	headerGens := []func(time.Duration) string{
		func(d time.Duration) string {
			// Value == earliest date to retry
			return seed.Add(d).UTC().Format(http.TimeFormat)
		},
		func(d time.Duration) string {
			// Value == seconds to wait
			return strconv.Itoa(int(d.Seconds()))
		},
	}

	for _, header := range retryHeaders {
		for _, gen := range headerGens {
			url := "http://bar"
			wanted := 5 * time.Hour
			_, clock := setUpAllFailures(url, 501, 1, map[string]string{header: gen(wanted)})

			_, _, err := ReadRemoteFile(url, "")
			if err == nil {
				t.Fatal("Expected request to fail with code 502")
			}

			if clock.TimesSlept() != 1 {
				t.Fatalf("Expected a single retry, but got %d", clock.TimesSlept())
			}

			got := clock.SleepPeriods[0]
			delta := time.Minute
			if got < wanted-delta || wanted+delta < got {
				t.Errorf("Expected a retry after roughly %s, but actually waited for %s", wanted, got)
			}
		}
	}
}

func TestShouldUseExponentialBackoffIfNoRetryHeader(t *testing.T) {
	MaxRequestDuration = time.Hour * 24

	url := "http://bar"
	retries := 5
	_, clock := setUpAllFailures(url, 501, retries, nil)

	_, _, err := ReadRemoteFile(url, "")
	if err == nil {
		t.Fatal("Expected request to fail with code 501")
	}

	if clock.TimesSlept() != retries {
		t.Fatalf("Expected %d retries, but got %d", retries, clock.TimesSlept())
	}

	var total time.Duration
	for _, p := range clock.SleepPeriods {
		total += p
	}

	delta := time.Millisecond * 100
	// exponential backoff: 1s + d1, 2s + d2, 4s + d3, 8s + d4 with dx being a random value in [0ms, 500ms]
	lower := (1<<uint(retries))*time.Second - time.Second
	upper := lower + time.Duration(retries*500)*time.Millisecond
	if total < lower-delta || upper+delta < total {
		t.Fatalf("Expected a total sleep time between %s and %s (%d retries, exponential backoff with fuzzing), but waited %s instead", lower, upper, retries, total)
	}
}

func TestDeadlineExceeded(t *testing.T) {
	MaxRequestDuration = time.Second * 8

	url := "http://bar"
	setUpAllFailures(url, 500, 10, nil)

	_, _, err := ReadRemoteFile(url, "")
	if err == nil {
		t.Fatal("Expected request to fail with code 500")
	}

	wantedPrefix := "could not fetch http://bar: unable to complete "
	wantedSuffix := " requests to http://bar within 8s. Most recent failure: HTTP 500"

	got := err.Error()
	sameError := strings.HasPrefix(got, wantedPrefix) && strings.HasSuffix(got, wantedSuffix)
	if !sameError {
		t.Fatalf("Expected error %q, but got %q", wantedPrefix+"???"+wantedSuffix, got)
	}
}

func TestNoRetryOnPermanentError(t *testing.T) {
	MaxRequestDuration = time.Hour

	url := "http://xyz"
	_, clock := setUpAllFailures(url, 404, 3, nil)

	_, _, err := ReadRemoteFile(url, "")
	if err == nil {
		t.Fatal("Expected request to fail with code 404")
	}

	wanted := "unexpected status code while reading http://xyz: 404"
	got := err.Error()
	if wanted != got {
		t.Fatalf("Expected error %q, but got %q", wanted, got)
	}

	if clock.TimesSlept() > 0 {
		t.Fatalf("Expected no retries for permanent error, but got %d", clock.TimesSlept())
	}
}

func setUpDownload(t *testing.T) (*FakeTransport, *fakeClock) {
	oldTransport, oldClock := DefaultTransport, RetryClock
	oldRetries, oldDuration := MaxRetries, MaxRequestDuration
	t.Cleanup(func() {
		DefaultTransport, RetryClock = oldTransport, oldClock
		MaxRetries, MaxRequestDuration = oldRetries, oldDuration
	})
	MaxRetries, MaxRequestDuration = 2, 30*time.Second
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	homedir.Reset()
	t.Cleanup(homedir.Reset)
	return setUp()
}

// Return bytes and an error together so a failed write can take precedence.
type interruptedBody struct {
	clock            *fakeClock
	closedBeforeWait bool
	readErr          error
}

func (b *interruptedBody) Read(p []byte) (int, error) {
	b.clock.now = b.clock.now.Add(35 * time.Second)
	return copy(p, "partial"), b.readErr
}

func (b *interruptedBody) Close() error {
	b.closedBeforeWait = b.clock.TimesSlept() == 0
	return nil
}

func TestDownloadBinaryRetriesSlowInterruptedBody(t *testing.T) {
	const url = "https://example.com/bazel"
	for _, readErr := range []error{io.ErrUnexpectedEOF, syscall.ECONNRESET, os.ErrDeadlineExceeded} {
		t.Run(readErr.Error(), func(t *testing.T) {
			transport, clock := setUpDownload(t)
			body := &interruptedBody{clock: clock, readErr: readErr}
			transport.responseCollection(url).Add(&http.Response{StatusCode: 200, Body: body}, nil)
			// The next response is shorter to expose a missing Truncate or Seek.
			transport.AddResponse(url, 200, "done", nil)
			path, err := DownloadBinary(url, t.TempDir(), "bazel", config.Null(), false)
			if err != nil {
				t.Fatal(err)
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != "done" {
				t.Fatalf("got %q, %v, want only the retried body", data, err)
			}
			if !body.closedBeforeWait || clock.TimesSlept() != 1 || len(transport.RequestedURLs) != 2 {
				t.Fatalf("expected close before one retry, got closed=%t waits=%v requests=%v", body.closedBeforeWait, clock.SleepPeriods, transport.RequestedURLs)
			}
		})
	}
}

func TestDownloadBinarySharesRetryBudget(t *testing.T) {
	const url = "https://example.com/bazel"
	for _, tc := range []struct {
		name    string
		retries int
		budget  time.Duration
		want    string
	}{
		{"count", 2, time.Minute, "after 2 retries"},
		{"deadline", 3, 7 * time.Second, "within 7s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport, clock := setUpDownload(t)
			MaxRetries, MaxRequestDuration = tc.retries, tc.budget
			interrupt := func() {
				body := io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF))
				transport.responseCollection(url).Add(&http.Response{StatusCode: 200, Body: body}, nil)
			}
			// 1s + jitter, Retry-After: 3, then a 4s backoff would exceed 7s.
			interrupt()
			transport.AddResponse(url, 503, "", map[string]string{"Retry-After": "3"})
			interrupt()
			dir := t.TempDir()
			_, err := DownloadBinary(url, dir, "bazel", config.Null(), false)
			if !errors.Is(err, io.ErrUnexpectedEOF) || !strings.Contains(err.Error(), tc.want) || strings.Count(err.Error(), url) != 1 {
				t.Fatalf("expected %q and unexpected EOF, got %v", tc.want, err)
			}
			if len(transport.RequestedURLs) != 3 || clock.TimesSlept() != 2 || clock.SleepPeriods[1] != 3*time.Second {
				t.Fatalf("expected two waits ending with 3s, got %v and %v", transport.RequestedURLs, clock.SleepPeriods)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Errorf("expected empty directory, got %v, %v", entries, err)
			}
		})
	}
}

func TestDownloadBinaryPermanentErrors(t *testing.T) {
	const url = "https://example.com/bazel"
	for _, tc := range []struct {
		name   string
		status int
		want   error
	}{
		{"not found", 404, NotFound},
		{"forbidden", 403, nil},
		{"canceled", 200, fmt.Errorf("read: %w", context.Canceled)},
		{"expired", 200, context.DeadlineExceeded},
		{"gzip header", 200, gzip.ErrHeader},
		{"gzip checksum", 200, gzip.ErrChecksum},
		{"deflate", 200, fmt.Errorf("read: %w", flate.CorruptInputError(1))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport, clock := setUpDownload(t)
			resp := createResponse(tc.status, "", nil)
			if tc.status == 200 {
				resp.Body = io.NopCloser(iotest.ErrReader(tc.want))
			}
			transport.responseCollection(url).Add(resp, nil)
			_, err := DownloadBinary(url, t.TempDir(), "bazel", config.Null(), false)
			if err == nil || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Fatalf("got %v, want failure %v", err, tc.want)
			}
			if tc.status == 403 && !strings.Contains(err.Error(), "403") {
				t.Errorf("expected HTTP 403, got %v", err)
			}
			if tc.status == 200 && strings.Count(err.Error(), url) != 1 {
				t.Errorf("expected URL once in %v", err)
			}
			if len(transport.RequestedURLs) != 1 || clock.TimesSlept() != 0 {
				t.Fatalf("unexpected retry: %v, %v", transport.RequestedURLs, clock.SleepPeriods)
			}
		})
	}
}

func TestDownloadToFileDoesNotRetryWriteError(t *testing.T) {
	for _, readErr := range []error{io.EOF, io.ErrUnexpectedEOF} {
		t.Run(readErr.Error(), func(t *testing.T) {
			transport, clock := setUpDownload(t)
			const url = "https://example.com/bazel"
			body := &interruptedBody{clock: clock, readErr: readErr}
			transport.responseCollection(url).Add(&http.Response{StatusCode: 200, Body: body}, nil)
			file, err := os.CreateTemp(t.TempDir(), "download")
			if err != nil {
				t.Fatal(err)
			}
			file.Close()
			err = downloadToFile(url, "", file, config.Null())
			if !errors.Is(err, os.ErrClosed) || !strings.Contains(err.Error(), "could not copy") || strings.Contains(err.Error(), "HTTP GET ") {
				t.Fatalf("expected write error without file reset, got %v", err)
			}
			if !body.closedBeforeWait || len(transport.RequestedURLs) != 1 || clock.TimesSlept() != 0 {
				t.Fatalf("expected close without retry, got closed=%t requests=%v waits=%v", body.closedBeforeWait, transport.RequestedURLs, clock.SleepPeriods)
			}
		})
	}
}

func TestDownloadBinaryRetriesRealHTTP2StreamReset(t *testing.T) {
	_, clock := setUpDownload(t)
	var attempts atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 {
			t.Errorf("expected HTTP/2 request, got HTTP/%d", r.ProtoMajor)
		}
		if attempts.Add(1) == 1 {
			w.Header().Set("Content-Length", "10")
			_, _ = io.WriteString(w, "partial")
			if err := http.NewResponseController(w).Flush(); err != nil {
				t.Errorf("flush: %v", err)
			}
			panic(http.ErrAbortHandler)
		}
		_, _ = io.WriteString(w, "done")
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	DefaultTransport = srv.Client().Transport

	path, err := DownloadBinary(srv.URL+"/bazel", t.TempDir(), "bazel", config.Null(), false)
	if err != nil {
		t.Fatalf("DownloadBinary failed after HTTP/2 stream reset: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "done" {
		t.Fatalf("got %q, %v, want \"done\"", data, err)
	}
	if attempts.Load() != 2 || clock.TimesSlept() != 1 {
		t.Fatalf("got %d attempts and %d sleeps, want 2 attempts and 1 sleep", attempts.Load(), clock.TimesSlept())
	}
}
