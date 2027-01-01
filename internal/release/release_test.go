package release

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const (
	latest = releases + "latest"
	moved  = "https://github.com/agentchute/rex-mail/releases/"
)

// fake answers in place of GitHub and writes down every question. An address without an
// answer fails the test.
type fake struct {
	t       *testing.T
	answers map[string]func(*http.Request) *http.Response
	asked   []string
	open    int // bodies not closed yet
}

func (f *fake) RoundTrip(r *http.Request) (*http.Response, error) {
	f.asked = append(f.asked, r.Method+" "+r.URL.String())
	answer := f.answers[r.URL.String()]
	if answer == nil {
		f.t.Errorf("unexpected question: %s %s", r.Method, r.URL)
		return nil, errors.New("no such address")
	}
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	res := answer(r)
	if res == nil {
		return nil, errors.New("connection refused")
	}
	f.open++
	res.Body = &counted{res.Body, f}
	return res, nil
}

type counted struct {
	io.ReadCloser
	f *fake
}

func (c *counted) Close() error {
	c.f.open--
	return c.ReadCloser.Close()
}

func reply(code int, body string, header ...string) func(*http.Request) *http.Response {
	return func(*http.Request) *http.Response {
		h := http.Header{}
		for i := 0; i < len(header); i += 2 {
			h.Add(header[i], header[i+1])
		}
		return &http.Response{StatusCode: code, Header: h, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body))}
	}
}

func to(place string) func(*http.Request) *http.Response {
	return reply(http.StatusFound, "", "Location", place)
}

func source(t *testing.T, answers map[string]func(*http.Request) *http.Response) (Source, *fake) {
	f := &fake{t: t, answers: answers}
	t.Cleanup(func() {
		if f.open != 0 {
			t.Errorf("%d answers were not closed", f.open)
		}
	})
	// What a person may have set for install.sh must not matter here.
	t.Setenv("AGENTCHUTE_REX_BASE_URL", "https://example.com")
	t.Setenv("AGENTCHUTE_REX_VERSION", "v0.0.1")
	return Source{f, production}, f
}

func TestUpdateCompare(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"v0.1.2", "v0.1.2", 0},
		{"v0.1.2", "v0.1.3", -1},
		{"v0.1.10", "v0.1.9", 1},
		{"v0.10.0", "v0.9.9", 1},
		{"v2.0.0", "v10.0.0", -1},
		{"v1.0.0", "v0.99.99", 1},
		{"v0.0.99999999999999999999999999", "v0.0.100000000000000000000000000", -1},
		{"v0.0.99999999999999999999999998", "v0.0.99999999999999999999999999", -1},
	} {
		if got, err := Compare(c.a, c.b); err != nil || got != c.want {
			t.Errorf("Compare(%s, %s) = %d, %v", c.a, c.b, got, err)
		}
		if got, err := Compare(c.b, c.a); err != nil || got != -c.want {
			t.Errorf("Compare(%s, %s) = %d, %v", c.b, c.a, got, err)
		}
	}
	for _, bad := range []string{"", "dev", "0.1.2", "v0.1", "v0.1.2.3", "v0.1.2-rc1", "v0.1.2+x", "v01.1.2", "v0.1.02", "v0.1.2\n", " v0.1.2", "v0.1.-2", "v0.1.٣", "V0.1.2"} {
		if _, err := Compare(bad, "v0.1.2"); err == nil {
			t.Errorf("%q passed as a version", bad)
		}
		if _, err := Compare("v0.1.2", bad); err == nil {
			t.Errorf("%q passed as the second version", bad)
		}
	}
}

func TestUpdateLatest(t *testing.T) {
	type answers = map[string]func(*http.Request) *http.Response
	here := Release{"v0.1.3", "AlexAvilov", "agentchute-rex"}
	for _, c := range []struct {
		name    string
		answers answers
		want    Release
		asks    int
	}{
		{"the usual answer", answers{latest: to(releases + "tag/v0.1.3")}, here, 1},
		{"an address without the host", answers{latest: to("/AlexAvilov/agentchute-rex/releases/tag/v0.1.3")}, here, 1},
		{"capitals and the usual port", answers{latest: to("https://GitHub.com:443/AlexAvilov/agentchute-rex/releases/tag/v0.1.3")}, here, 1},
		{"a moved repository", answers{
			latest:           reply(http.StatusMovedPermanently, "", "Location", moved+"latest"),
			moved + "latest": to(moved + "tag/v0.1.3"),
		}, Release{"v0.1.3", "agentchute", "rex-mail"}, 2},
		{"five redirects", answers{
			latest:                     to("https://github.com/a"),
			"https://github.com/a":     to("/b?x=1"),
			"https://github.com/b?x=1": to("/c"),
			"https://github.com/c":     to(latest + "2"),
			latest + "2":               to(releases + "tag/v0.1.3"),
		}, here, 5},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, f := source(t, c.answers)
			got, err := s.Latest(t.Context())
			if err != nil || got != c.want || len(f.asked) != c.asks {
				t.Errorf("got %+v, %v after %q", got, err, f.asked)
			}
			for _, question := range f.asked {
				if !strings.HasPrefix(question, "HEAD ") {
					t.Errorf("a page was fetched: %s", question)
				}
			}
		})
	}
}

func TestUpdateLatestRefused(t *testing.T) {
	for _, c := range []struct {
		name   string
		answer func(*http.Request) *http.Response
		say    string
	}{
		{"another site", to("https://example.com/AlexAvilov/agentchute-rex/releases/tag/v9.9.9"), install},
		{"a name that only ends like GitHub", to("https://evilgithub.com/a/b/releases/tag/v9.9.9"), install},
		{"a name that only begins like GitHub", to("https://github.com.example.com/a/b/releases/tag/v9.9.9"), install},
		{"GitHub's file host", to("https://objects.githubusercontent.com/a/b/releases/tag/v9.9.9"), install},
		{"no secure connection", to("http://github.com/AlexAvilov/agentchute-rex/releases/tag/v9.9.9"), install},
		{"another port", to("https://github.com:8443/AlexAvilov/agentchute-rex/releases/tag/v9.9.9"), install},
		{"a user in the address", to("https://github.com@example.com/a/b/releases/tag/v9.9.9"), install},
		{"a user at GitHub", to("https://me:secret@github.com/a/b/releases/tag/v9.9.9"), install},
		{"another kind of address", to("file:///github.com/a/b/releases/tag/v9.9.9"), install},
		{"an address that cannot be read", to("https://github.com/%zz"), "cannot be read"},
		{"no address", reply(http.StatusFound, ""), "one clear address"},
		{"two addresses", reply(http.StatusFound, "", "Location", releases+"tag/v0.1.3", "Location", releases+"tag/v0.1.4"), "one clear address"},
		{"no release yet", to("/AlexAvilov/agentchute-rex/releases"), "no release"},
		{"an unfinished version", to(releases + "tag/v0.1.3-rc1"), "v1.2.3"},
		{"a tag that is no version", to(releases + "tag/nightly"), "v1.2.3"},
		{"no tag", to(releases + "tag/"), "v1.2.3"},
		{"more behind the tag", to(releases + "tag/v0.1.3/x"), "v1.2.3"},
		{"a hidden separator", to(releases + "tag/x%2Fv0.1.3"), "v1.2.3"},
		{"a hidden owner", to("https://github.com/a%2Fb/c/releases/tag/v0.1.3"), "v1.2.3"},
		{"a deeper place", to("https://github.com/a/b/c/releases/tag/v0.1.3"), "v1.2.3"},
		{"a question behind the tag", to(releases + "tag/v0.1.3?x=1"), "v1.2.3"},
		{"a mark behind the tag", to(releases + "tag/v0.1.3#x"), "v1.2.3"},
		{"a page", reply(http.StatusOK, "hello"), "200 OK"},
		{"no such repository", reply(http.StatusNotFound, ""), "404 Not Found"},
		{"GitHub is ill", reply(http.StatusServiceUnavailable, ""), "503 Service Unavailable"},
		{"a circle", to(latest), "too many redirects"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, f := source(t, map[string]func(*http.Request) *http.Response{latest: c.answer})
			got, err := s.Latest(t.Context())
			if err == nil || got != (Release{}) || !strings.Contains(err.Error(), c.say) {
				t.Errorf("got %+v, %v", got, err)
			}
			if errors.Is(err, ErrUnreachable) {
				t.Errorf("a refused answer counts as no answer: %v", err)
			}
			if err != nil && strings.Contains(err.Error(), "secret") {
				t.Errorf("the error repeats a password: %v", err)
			}
			if len(f.asked) > production.redirects {
				t.Errorf("%d questions", len(f.asked))
			}
		})
	}
}

func TestUpdateUnreachable(t *testing.T) {
	silent := func(r *http.Request) *http.Response { <-r.Context().Done(); return nil }
	refused := func(*http.Request) *http.Response { return nil }
	s, _ := source(t, map[string]func(*http.Request) *http.Response{latest: refused})
	if _, err := s.Latest(t.Context()); !errors.Is(err, ErrUnreachable) || !strings.Contains(err.Error(), "connection refused") {
		t.Errorf("no connection: %v", err)
	}
	s, _ = source(t, map[string]func(*http.Request) *http.Response{latest: silent})
	s.limits.lookup = 50 * time.Millisecond
	if _, err := s.Latest(t.Context()); !errors.Is(err, ErrUnreachable) || !strings.Contains(err.Error(), "no answer within 50ms") {
		t.Errorf("no answer: %v", err)
	}
	// Stopped by the person, also with a cause of its own, as signal.NotifyContext gives.
	for _, cause := range []error{nil, errors.New("interrupt signal received")} {
		ctx, cancel := context.WithCancelCause(t.Context())
		s, _ = source(t, map[string]func(*http.Request) *http.Response{latest: func(r *http.Request) *http.Response {
			cancel(cause)
			return silent(r)
		}})
		if _, err := s.Latest(ctx); !errors.Is(err, context.Canceled) || errors.Is(err, ErrUnreachable) {
			t.Errorf("stopped with %v: %v", cause, err)
		}
	}
}

// The transport of the real program must not accept a server that only claims to be GitHub,
// and must use the proxy a person has set.
func TestUpdateTransport(t *testing.T) {
	asked := false
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked = true }))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	real := GitHub().transport.(*http.Transport)
	if real.TLSClientConfig != nil && real.TLSClientConfig.InsecureSkipVerify {
		t.Error("secure connections are not checked")
	}
	if real.Proxy == nil {
		t.Error("HTTPS_PROXY is ignored")
	}
	real.Proxy = nil
	real.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, network, server.Listener.Addr().String())
	}
	defer real.CloseIdleConnections()
	if _, err := (Source{real, production}).Latest(t.Context()); !errors.Is(err, ErrUnreachable) || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("a false GitHub was accepted: %v", err)
	}
	if asked {
		t.Error("the false GitHub got the question")
	}
}

func TestUpdateRedirectHosts(t *testing.T) {
	at, _ := url.Parse(releases + "download/v0.1.3/checksums.txt")
	for _, c := range []struct {
		place string
		good  bool
	}{
		{"https://release-assets.githubusercontent.com/x?sig=secret", true},
		{"https://objects.githubusercontent.com/x?sig=secret", true},
		{"https://new.place.GithubUserContent.com/x?sig=secret", true},
		{"https://githubusercontent.com/x?sig=secret", false},
		{"https://evilgithubusercontent.com/x?sig=secret", false},
		{"https://.githubusercontent.com/x?sig=secret", false},
		{"https://release-assets.githubusercontent.com.example.com/x?sig=secret", false},
		{"https://release-assets.githubusercontent.com./x?sig=secret", false},
		{"https://release-assets.githubusercontent.com:444/x?sig=secret", false},
		{"http://release-assets.githubusercontent.com/x?sig=secret", false},
		{"https://example.com\\@github.com/x?sig=secret", false},
	} {
		s, f := source(t, map[string]func(*http.Request) *http.Response{at.String(): to(c.place)})
		if c.good {
			next, err := at.Parse(c.place)
			if err != nil {
				t.Fatal(err)
			}
			f.answers[next.String()] = reply(http.StatusOK, "list")
		}
		data, err := s.fetch(t.Context(), "v0.1.3", "checksums.txt", 100)
		if c.good != (err == nil) || c.good && string(data) != "list" {
			t.Errorf("%s: %q, %v", c.place, data, err)
		}
		if err != nil && (strings.Contains(err.Error(), "secret") || errors.Is(err, ErrUnreachable)) {
			t.Errorf("%s: error %v", c.place, err)
		}
	}
}
