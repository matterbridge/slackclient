package slackclient

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type apiStatsRoundTripFunc func(*http.Request) (*http.Response, error)

func (f apiStatsRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func newSeqSlackRoundTripper(seq *atomic.Int32, errNet error) http.RoundTripper {
	return apiStatsRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
		time.Sleep(2 * time.Millisecond)

		switch seq.Add(1) {
		case 1:
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
		case 2:
			return &http.Response{StatusCode: http.StatusTooManyRequests, Body: io.NopCloser(strings.NewReader(`{"ok":false}`))}, nil
		case 3:
			return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader(`{"ok":false}`))}, nil
		case 4:
			return nil, errNet
		default:
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
		}
	})
}

func doTestSlackCall(hc *httpClient, rawURL string) error {
	req, err := http.NewRequest(http.MethodPost, rawURL, http.NoBody)
	if err != nil {
		return err
	}

	resp, doErr := hc.Do(req)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}

	return doErr
}

func TestClientAPIStatsNilAndZero(t *testing.T) {
	var nilClient *Client
	if got := nilClient.APIStats(); got != (APIStats{}) {
		t.Fatalf("nil Client.APIStats() = %+v, want zero", got)
	}

	c := &Client{}
	if got := c.APIStats(); got != (APIStats{}) {
		t.Fatalf("zero Client.APIStats() = %+v, want zero", got)
	}
}

func TestHTTPClientAndPostFormRecordAPIStats(t *testing.T) {
	c := New(Credentials{})
	errNet := errors.New("connection reset")

	var seq atomic.Int32

	fake := newSeqSlackRoundTripper(&seq, errNet)
	hc := newHTTPClientWithOpts("", "", 5*time.Second, false, c.logger, c.apiLogger, &c.apiStats)
	hc.c.Transport = fake

	for i := range 4 {
		doErr := doTestSlackCall(hc, "https://slack.com/api/rtm.connect")
		if i == 3 && !errors.Is(doErr, errNet) {
			t.Fatalf("call 4 error = %v, want %v", doErr, errNet)
		}
	}

	formClient := &http.Client{Transport: fake}

	_, err := postFormContext(t.Context(), formClient, "https://slack.com/api/auth.findTeam", "", url.Values{"domain": {"example"}}, &c.apiStats)
	if err != nil {
		t.Fatalf("postFormContext: %v", err)
	}

	got := c.APIStats()
	if got.Calls != 5 || got.Errors != 3 || got.RateLimits != 1 || got.TotalMs < 5 {
		t.Fatalf("unexpected APIStats: %+v", got)
	}
}

func TestHTTPClientAPIStatsConcurrent(t *testing.T) {
	c := New(Credentials{})
	hc := newHTTPClientWithOpts("", "", 5*time.Second, false, nil, nil, &c.apiStats)
	hc.c.Transport = apiStatsRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
	})

	var wg sync.WaitGroup

	for range 4 {
		wg.Go(func() {
			for range 25 {
				_ = doTestSlackCall(hc, "https://slack.com/api/users.list")
				_ = c.APIStats()
			}
		})
	}

	wg.Wait()

	got := c.APIStats()
	if got.Calls != 100 || got.Errors != 0 || got.RateLimits != 0 {
		t.Fatalf("unexpected concurrent APIStats: %+v", got)
	}
}
