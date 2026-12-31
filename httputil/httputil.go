// Package httputil offers functions to read and download files via HTTP.
package httputil

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	_ "embed"
	b64 "encoding/base64"
	"errors"
	"fmt"
	"golang.org/x/crypto/openpgp"
	"io"
	"log"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	netrc "github.com/bgentry/go-netrc/netrc"
	homedir "github.com/mitchellh/go-homedir"

	"github.com/bazelbuild/bazelisk/config"
	"github.com/bazelbuild/bazelisk/httputil/progress"
)

var (
	// DefaultTransport specifies the http.RoundTripper that is used for any network traffic, and may be replaced with a dummy implementation for unit testing.
	DefaultTransport = http.DefaultTransport
	// UserAgent is passed to every HTTP request as part of the 'User-Agent' header.
	UserAgent   = "Bazelisk"
	linkPattern = regexp.MustCompile(`<(.*?)>; rel="(\w+)"`)

	// RetryClock is used for waiting between HTTP request retries.
	RetryClock = Clock(&realClock{})
	// MaxRetries specifies how often non-fatally failing HTTP requests should be retried.
	MaxRetries = 4
	// MaxRequestDuration limits when another attempt may start. It includes
	// request setup and backoff, but excludes time spent copying a binary.
	MaxRequestDuration = time.Second * 30
	retryHeaders       = []string{"Retry-After", "X-RateLimit-Reset", "Rate-Limit-Reset"}
	NotFound           = errors.New("not found")

	//go:embed bazel-release.pub.gpg
	VerificationKey []byte
)

// Clock keeps track of time. It can return the current time, as well as move forward by sleeping for a certain period.
type Clock interface {
	Sleep(time.Duration)
	Now() time.Time
}

type realClock struct{}

func (*realClock) Sleep(d time.Duration) {
	time.Sleep(d)
}

func (*realClock) Now() time.Time {
	return time.Now()
}

// ReadRemoteFile returns the contents of the given file, using the supplied Authorization header value, if set. It also returns the HTTP headers.
// If the request fails with a transient error it will retry the request for at most MaxRetries times.
// It obeys HTTP headers such as "Retry-After" when calculating the start time of the next attempt.
// If no such header is present, it uses an exponential backoff strategy.
func ReadRemoteFile(url string, auth string) ([]byte, http.Header, error) {
	res, err := get(url, auth)
	if err != nil {
		return nil, nil, fmt.Errorf("could not fetch %s: %w", url, err)
	}
	defer res.Body.Close()

	if res.StatusCode != 200 {
		return nil, res.Header, fmt.Errorf("unexpected status code while reading %s: %v", url, res.StatusCode)
	}

	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, res.Header, fmt.Errorf("failed to read content at %s: %v", url, err)
	}
	return body, res.Header, nil
}

func get(url, auth string) (*http.Response, error) {
	return getWithBody(url, auth, nil)
}

// getWithBody lets a binary download retry an interrupted 200 response within
// the same budget as request errors and retryable HTTP status codes.
func getWithBody(url, auth string, copyBody func(*http.Response) (retry bool, err error)) (*http.Response, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("could not create request: %v", err)
	}

	req.Header.Set("User-Agent", UserAgent)
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	client := &http.Client{Transport: DefaultTransport}
	deadline := RetryClock.Now().Add(MaxRequestDuration)
	var lastFailure error
	for attempt := 0; attempt <= MaxRetries; attempt++ {
		res, err := client.Do(req)
		retry := shouldRetry(res, err)
		if err == nil && res.StatusCode == http.StatusOK && copyBody != nil {
			copyStart := RetryClock.Now()
			retry, err = copyBody(res)
			// A slow transfer shouldn't consume the remaining retry budget.
			deadline = deadline.Add(RetryClock.Now().Sub(copyStart))
		}
		if err == nil && !retry {
			return res, nil
		}

		if res != nil {
			// Release the response before waiting or returning a copy error.
			// See https://github.com/googleapis/google-cloud-go/issues/7440#issuecomment-1491008639
			res.Body.Close()
		}

		if !retry {
			return nil, err
		}
		lastFailure = err
		if err == nil {
			lastFailure = fmt.Errorf("HTTP %d", res.StatusCode)
		}
		waitFor, err := getWaitPeriod(res, err, attempt)
		if err != nil {
			return nil, err
		}

		nextTryAt := RetryClock.Now().Add(waitFor)
		if nextTryAt.After(deadline) {
			return nil, fmt.Errorf("unable to complete %d requests to %s within %v. Most recent failure: %w", attempt+1, url, MaxRequestDuration, lastFailure)
		}
		if attempt < MaxRetries {
			RetryClock.Sleep(waitFor)
		}
	}
	return nil, fmt.Errorf("unable to complete request to %s after %d retries. Most recent failure: %w", url, MaxRetries, lastFailure)
}

func shouldRetry(res *http.Response, err error) bool {
	// Retry if the client failed to speak HTTP.
	if err != nil {
		return true
	}
	// For HTTP: only retry on non-permanent/fatal errors.
	return res.StatusCode == 429 || (500 <= res.StatusCode && res.StatusCode <= 504)
}

func getWaitPeriod(res *http.Response, err error, attempt int) (time.Duration, error) {
	if err == nil {
		// If HTTP works, check if the server told us when to retry
		for _, header := range retryHeaders {
			if value := res.Header[header]; len(value) > 0 {
				return parseRetryHeader(value[0])
			}
		}
	}
	// Let's just use exponential backoff: 1s + d1, 2s + d2, 4s + d3, 8s + d4 with dx being a random value in [0ms, 500ms]
	return time.Duration(1<<uint(attempt))*time.Second + time.Duration(rand.Intn(500))*time.Millisecond, nil
}

func parseRetryHeader(value string) (time.Duration, error) {
	// Depending on the server the header value can be a number of seconds (how long to wait) or an actual date (when to retry).
	if seconds, err := strconv.Atoi(value); err == nil {
		return time.Second * time.Duration(seconds), nil
	}
	t, err := http.ParseTime(value)
	if err != nil {
		return 0, err
	}
	return time.Until(t), nil
}

// tryFindNetrcFileCreds returns base64-encoded login:password found in the NETRC file (or ~/.netrc) for a given `host`.
func tryFindNetrcFileCreds(host string, config config.Config) (string, error) {
	explicitFile := config.Get("NETRC")
	file := explicitFile
	if file == "" {
		dir, err := homedir.Dir()
		if err != nil {
			return "", nil
		}
		file = filepath.Join(dir, ".netrc")
	}

	n, err := netrc.ParseFile(file)
	if err != nil {
		if explicitFile == "" && errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("could not read or parse netrc file %s: %w", file, err)
	}

	m := n.FindMachine(host)
	if m == nil || (m.Login == "" && m.Password == "") {
		// If the host is not found or has no credentials, proceed without an Authorization header,
		// because the remote host may not require authentication.
		log.Printf("Skipping basic authentication for %s because no credentials found in %s", host, file)
		return "", nil
	}

	log.Printf("Using basic authentication credentials for host %s from %s", host, file)

	token := b64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("%s:%s", m.Login, m.Password)))
	return fmt.Sprintf("Basic %s", token), nil
}

// DownloadBinary downloads a file from the given URL into the specified location, marks it executable and returns its full path.
func DownloadBinary(originURL, destDir, destFile string, config config.Config, verifySignature bool) (string, error) {
	err := os.MkdirAll(destDir, 0755)
	if err != nil {
		return "", fmt.Errorf("could not create directory %s: %v", destDir, err)
	}
	destinationPath := filepath.Join(destDir, destFile)

	if _, err := os.Stat(destinationPath); err != nil {
		tmpfile, err := os.CreateTemp(destDir, "download")
		if err != nil {
			return "", fmt.Errorf("could not create temporary file: %v", err)
		}
		defer func() {
			err := tmpfile.Close()
			if err == nil {
				os.Remove(tmpfile.Name())
			}
		}()

		u, err := url.Parse(originURL)
		if err != nil {
			// originURL supposed to be valid
			return "", err
		}

		log.Printf("Downloading %s...", originURL)

		auth, err := tryFindNetrcFileCreds(u.Host, config)
		if err != nil {
			return "", err
		}

		err = downloadToFile(originURL, auth, tmpfile, config)
		if err != nil {
			return "", err
		}

		err = os.Chmod(tmpfile.Name(), 0755)
		if err != nil {
			return "", fmt.Errorf("could not chmod file %s: %v", tmpfile.Name(), err)
		}

		if verifySignature {
			signatureURL := originURL + ".sig"

			signature, err := get(signatureURL, "")
			if err != nil {
				return "", fmt.Errorf("HTTP GET %s failed: %v", signatureURL, err)
			}
			defer signature.Body.Close()

			if signature.StatusCode != 200 {
				return "", fmt.Errorf("HTTP GET %s failed with error %v", signatureURL, signature.StatusCode)
			}

			keys, err := openpgp.ReadArmoredKeyRing(bytes.NewReader(VerificationKey))
			if err != nil {
				return "", fmt.Errorf("failed to load the embedded Verification Key")
			}

			if len(keys) != 1 {
				return "", fmt.Errorf("failed to load the embedded Verification Key")
			}

			tmpfile.Seek(0, io.SeekStart)

			entity, err := openpgp.CheckDetachedSignature(keys, tmpfile, signature.Body)
			if err != nil {
				return "", fmt.Errorf("failed to verify the downloaded file using signature from %s", signatureURL)
			}

			for _, identity := range entity.Identities {
				log.Printf("Signed by %s", identity.Name)
			}
		}

		tmpfile.Close()
		err = os.Rename(tmpfile.Name(), destinationPath)
		if err != nil {
			return "", fmt.Errorf("could not move %s to %s: %v", tmpfile.Name(), destinationPath, err)
		}
	}

	return destinationPath, nil
}

// readErrTracker records non-EOF errors returned by an underlying reader so
// downloadToFile can distinguish network read failures from local file write
// errors returned by io.Copy.
type readErrTracker struct {
	r   io.Reader
	err error
}

func (t *readErrTracker) Read(p []byte) (int, error) {
	n, err := t.r.Read(p)
	if err != nil && err != io.EOF {
		t.err = err
	}
	return n, err
}

// A body read can also fail because the request was canceled or net/http
// couldn't decode a gzip response. Neither calls for another full download.
func (t *readErrTracker) shouldRetry(err error) bool {
	if t.err == nil || !errors.Is(err, t.err) {
		return false // io.Copy reported a write error.
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, gzip.ErrHeader) || errors.Is(err, gzip.ErrChecksum) {
		return false
	}
	_, corrupt := errors.AsType[flate.CorruptInputError](err)
	return !corrupt
}

func downloadToFile(url, auth string, file *os.File, config config.Config) error {
	resp, err := getWithBody(url, auth, func(resp *http.Response) (bool, error) {
		tracker := &readErrTracker{r: resp.Body}
		dst := progress.Writer(file, "Downloading", resp.ContentLength, config)
		_, err := io.Copy(dst, tracker)
		progress.Finish(config)
		if err == nil {
			return false, nil
		}

		if !tracker.shouldRetry(err) {
			return false, fmt.Errorf("could not copy from %s to %s: %w", url, file.Name(), err)
		}

		// Start the next GET with an empty file even if its response is shorter.
		if resetErr := file.Truncate(0); resetErr != nil {
			return false, fmt.Errorf("could not reset temporary file %s: %w", file.Name(), resetErr)
		}
		if _, resetErr := file.Seek(0, io.SeekStart); resetErr != nil {
			return false, fmt.Errorf("could not reset temporary file %s: %w", file.Name(), resetErr)
		}
		return true, err
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return NotFound
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP GET %s failed with error %v", url, resp.StatusCode)
	}
	return nil
}

// ContentMerger is a function that merges multiple HTTP payloads into a single message.
type ContentMerger func([][]byte) ([]byte, error)

// MaybeDownload downloads a file from the given url and caches the result under bazeliskHome.
// It skips the download if the file already exists and is not outdated.
// Parameter ´description´ is only used to provide better error messages.
// Parameter `auth` is a value of "Authorization" HTTP header.
func MaybeDownload(bazeliskHome, url, filename, description, auth string, merger ContentMerger) ([]byte, error) {
	cachePath := filepath.Join(bazeliskHome, filename)
	if cacheStat, err := os.Stat(cachePath); err == nil {
		if time.Since(cacheStat.ModTime()).Hours() < 1 {
			res, err := os.ReadFile(cachePath)
			if err != nil {
				return nil, fmt.Errorf("could not read %s: %v", cachePath, err)
			}
			return res, nil
		}
	}

	contents := make([][]byte, 0)
	nextURL := url
	for nextURL != "" {
		// We could also use go-github here, but I can't get it to build with Bazel's rules_go and it pulls in a lot of dependencies.
		body, headers, err := ReadRemoteFile(nextURL, auth)
		if err != nil {
			return nil, fmt.Errorf("could not download %s: %v", description, err)
		}
		contents = append(contents, body)
		nextURL = getNextURL(headers)
	}

	merged, err := merger(contents)
	if err != nil {
		return nil, fmt.Errorf("failed to merge %d chunks from %s: %v", len(contents), url, err)
	}

	err = os.WriteFile(cachePath, merged, 0666)
	if err != nil {
		return nil, fmt.Errorf("could not create %s: %v", cachePath, err)
	}

	return merged, nil
}

func getNextURL(headers http.Header) string {
	links := headers["Link"]
	if len(links) != 1 {
		return ""
	}
	for _, m := range linkPattern.FindAllStringSubmatch(links[0], -1) {
		if m[2] == "next" {
			return m[1]
		}
	}
	return ""
}
