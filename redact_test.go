package slackclient

import (
	"bytes"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/slack-go/slack"
)

func TestSetRedactMessageLogsParsing(t *testing.T) {
	var nilClient *Client
	nilClient.SetRedactMessageLogs("all")

	var buf bytes.Buffer

	c := New(Credentials{})
	c.rootLogger.SetOutput(&buf)
	c.rootLogger.SetLevel(logrus.WarnLevel)

	cases := []struct {
		in      string
		want    int32
		wantWrn bool
	}{
		{"", redactLevelOff, false},
		{"off", redactLevelOff, false},
		{"false", redactLevelOff, false},
		{"content", redactLevelContent, false},
		{"true", redactLevelContent, false},
		{"users", redactLevelUsers, false},
		{"all", redactLevelAll, false},
		{"unknown", redactLevelAll, true},
	}

	for _, tc := range cases {
		buf.Reset()
		c.SetRedactMessageLogs(tc.in)

		if got := c.redactLevel(); got != tc.want {
			t.Fatalf("SetRedactMessageLogs(%q) = %d, want %d", tc.in, got, tc.want)
		}

		hasWarn := strings.Contains(buf.String(), "Failed to parse specified redact-message-logs level")
		if hasWarn != tc.wantWrn {
			t.Fatalf("SetRedactMessageLogs(%q): warn=%v, want %v", tc.in, hasWarn, tc.wantWrn)
		}
	}
}

func TestSlackLogAdapterRedactsOnlyAtAll(t *testing.T) {
	const rawLine = "Sending request: text=confidential-body&token=xoxb-hidden"

	var apiBuf bytes.Buffer

	c := New(Credentials{})
	c.rootAPILogger.SetOutput(&apiBuf)
	c.rootAPILogger.SetLevel(logrus.TraceLevel)

	adapter := slackLogAdapter{logger: c.apiLogger, redactLogs: &c.redactLogs}

	for _, level := range []string{"off", "content", "users"} {
		apiBuf.Reset()
		c.SetRedactMessageLogs(level)

		err := adapter.Output(2, rawLine+"\n")
		if err != nil {
			t.Fatalf("Output(%s): %v", level, err)
		}

		if !strings.Contains(apiBuf.String(), rawLine) {
			t.Fatalf("level %q should keep SDK trace line, got %q", level, apiBuf.String())
		}
	}

	apiBuf.Reset()
	c.SetRedactMessageLogs("all")

	err := adapter.Output(2, rawLine+"\n")
	if err != nil {
		t.Fatalf("Output(all): %v", err)
	}

	out := apiBuf.String()
	if strings.Contains(out, "confidential-body") || !strings.Contains(out, "slack SDK: [redacted,") {
		t.Fatalf("level all should redact SDK trace line, got %q", out)
	}
}

func TestHTTPClientDoSanitizesQueryAndRedactsErrors(t *testing.T) {
	const (
		queryToken = "ticket-value-xyz"
		errDetail  = "proxy-backend-detail"
	)

	var apiBuf bytes.Buffer

	c := New(Credentials{})
	c.rootAPILogger.SetOutput(&apiBuf)
	c.rootAPILogger.SetLevel(logrus.WarnLevel)

	hc := newHTTPClient("", time.Second, c.logger, c.apiLogger)
	hc.redactLogs = &c.redactLogs
	hc.c.Transport = slackRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
		return nil, errors.New(errDetail)
	})

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://slack.com/api/chat.getPermalink?token="+queryToken, nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	// Even at "off", query string must be stripped from logged *url.Error.
	c.SetRedactMessageLogs("off")

	resp, _ := hc.Do(req)
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}

	out := apiBuf.String()
	if strings.Contains(out, queryToken) {
		t.Fatalf("off level leaked URL query string: %q", out)
	}

	if !strings.Contains(out, errDetail) {
		t.Fatalf("off level should retain non-URL error detail: %q", out)
	}

	// At "content", full error detail is redacted.
	apiBuf.Reset()
	c.SetRedactMessageLogs("content")

	resp, _ = hc.Do(req)
	if resp != nil && resp.Body != nil {
		resp.Body.Close()
	}

	out = apiBuf.String()
	if strings.Contains(out, queryToken) || strings.Contains(out, errDetail) || !strings.Contains(out, "[redacted,") {
		t.Fatalf("content level should redact transport error: %q", out)
	}
}

func TestSlackTeamRedactionAtAll(t *testing.T) {
	c := New(Credentials{})
	c.info = &slack.Info{Team: &slack.Team{ID: "T1", Name: "acme-corp"}}

	for _, lvl := range []string{"off", "content", "users"} {
		c.SetRedactMessageLogs(lvl)

		if got := c.teamLogSuffix(); got != " in team acme-corp" {
			t.Fatalf("level %q: teamLogSuffix() = %q", lvl, got)
		}
	}

	c.SetRedactMessageLogs("all")

	if got := c.teamLogSuffix(); got != " in team [redacted]" {
		t.Fatalf("level all: teamLogSuffix() = %q", got)
	}
}

type slackRoundTripFunc func(*http.Request) (*http.Response, error)

func (f slackRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}
