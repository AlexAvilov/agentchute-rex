// Package release finds the newest release of this program on GitHub and puts its program,
// checked, beside the installed one. It replaces nothing.
package release

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// The one source of releases. No setting changes it.
const (
	releases = "https://github.com/AlexAvilov/agentchute-rex/releases/"
	install  = "curl -fsSL https://raw.githubusercontent.com/AlexAvilov/agentchute-rex/main/install.sh | sh"
)

// ErrUnreachable means that GitHub gave no answer: no name lookup, no connection, no secure
// connection, or none in time. An answer that is refused is another error.
var ErrUnreachable = errors.New("cannot reach GitHub")

var errLarge = errors.New("larger than this version accepts")

// Source is where releases come from.
type Source struct {
	transport http.RoundTripper
	limits    limits
}

// Release is the newest release. Owner and Repo say where GitHub keeps the repository now.
type Release struct{ Tag, Owner, Repo string }

// GitHub is the only source of the program.
func GitHub() Source { return Source{transport(), production} }

var stable = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// Compare returns -1, 0 or 1 when a is older than, the same as or newer than b. Both must
// have the form v1.2.3.
func Compare(a, b string) (int, error) {
	left, right := stable.FindStringSubmatch(a), stable.FindStringSubmatch(b)
	if left == nil || right == nil {
		return 0, fmt.Errorf("%q and %q are not both versions like v1.2.3", a, b)
	}
	for i := 1; i < len(left); i++ {
		// Without leading zeros the longer number is the larger one, whatever its size.
		if d := len(left[i]) - len(right[i]); d != 0 {
			return max(-1, min(d, 1)), nil
		}
		if d := strings.Compare(left[i], right[i]); d != 0 {
			return d, nil
		}
	}
	return 0, nil
}

// Hosts that GitHub may send us to, for the newest release and for a file. It has changed
// the host of files before, so any host below its own domain will do for those.
var (
	pages = regexp.MustCompile(`^github\.com$`)
	files = regexp.MustCompile(`^(github\.com|([a-z0-9-]+\.)+githubusercontent\.com)$`)
)

var (
	tagPath  = regexp.MustCompile(`^/([A-Za-z0-9_-]+)/([A-Za-z0-9._-]+)/releases/tag/([^/]+)$`)
	listPath = regexp.MustCompile(`^/[^/]+/[^/]+/releases/?$`)
)

// Latest asks GitHub once for the newest release. The answer is an address, so no page is
// fetched. GitHub first names a new place when the repository has moved.
func (s Source) Latest(ctx context.Context) (Release, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, s.limits.lookup, late{"no answer within", s.limits.lookup})
	defer cancel()
	at, err := url.Parse(releases + "latest")
	if err != nil {
		return Release{}, err
	}
	for range s.limits.redirects {
		answer, err := s.ask(ctx, http.MethodHead, at)
		if err != nil {
			return Release{}, err
		}
		answer.Body.Close()
		to, err := redirect(at, answer, pages)
		if err != nil {
			return Release{}, err
		}
		if to == nil {
			return Release{}, fmt.Errorf("GitHub did not name the newest release: it answered %s", status(answer))
		}
		path := to.EscapedPath()
		if listPath.MatchString(path) {
			return Release{}, errors.New("GitHub has no release of agentchute-rex")
		}
		if strings.Contains(path, "/releases/tag/") {
			part := tagPath.FindStringSubmatch(path)
			if part == nil || !stable.MatchString(part[3]) || to.RawQuery != "" || to.ForceQuery || to.Fragment != "" {
				return Release{}, fmt.Errorf("the newest release on GitHub is %q, not a version like v1.2.3", path)
			}
			return Release{Tag: part[3], Owner: part[1], Repo: part[2]}, nil
		}
		at = to
	}
	return Release{}, errors.New("GitHub did not name the newest release: too many redirects")
}

// fetch downloads one file of a release.
func (s Source) fetch(ctx context.Context, tag, file string, limit int64) ([]byte, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	quiet := time.AfterFunc(s.limits.quiet, func() {
		cancel(late{"nothing arrived for", s.limits.quiet})
	})
	defer quiet.Stop()
	at, err := url.Parse(releases + "download/" + tag + "/" + file)
	if err != nil {
		return nil, err
	}
	for range s.limits.redirects + 1 {
		answer, err := s.ask(ctx, http.MethodGet, at)
		if err != nil {
			return nil, err
		}
		quiet.Reset(s.limits.quiet)
		to, err := redirect(at, answer, files)
		if err != nil || to != nil {
			answer.Body.Close()
			if err != nil {
				return nil, err
			}
			at = to
			continue
		}
		defer answer.Body.Close()
		if answer.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("GitHub did not send %s of %s: it answered %s", file, tag, status(answer))
		}
		if answer.ContentLength > limit {
			return nil, fmt.Errorf("%s of %s is %w", file, tag, errLarge)
		}
		data, err := io.ReadAll(&bounded{from: answer.Body, left: limit, got: func() { quiet.Reset(s.limits.quiet) }})
		if errors.Is(err, errLarge) {
			return nil, fmt.Errorf("%s of %s is %w", file, tag, err)
		}
		if err != nil {
			return nil, unreachable(ctx, err)
		}
		return data, nil
	}
	return nil, fmt.Errorf("GitHub did not send %s of %s: too many redirects", file, tag)
}

// ask sends one request. It uses the transport itself, not an http.Client: nothing follows a
// redirect unseen, and no error repeats the signed address of a download.
func (s Source) ask(ctx context.Context, method string, at *url.URL) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, at.String(), nil)
	if err != nil {
		return nil, errors.New("GitHub named an address that cannot be used")
	}
	request.Header.Set("User-Agent", "agentchute-rex")
	request.Header.Set("Accept-Encoding", "identity") // the checksum is of the file as stored
	answer, err := s.transport.RoundTrip(request)
	if err != nil {
		return nil, unreachable(ctx, err)
	}
	return answer, nil
}

// late is the reason of a call that one of our own limits has ended.
type late struct {
	what  string
	limit time.Duration
}

func (l late) Error() string { return l.what + " " + l.limit.String() }

// ended gives the reason in ctx, which says more than the error it caused. A call that the
// person has stopped ends with context.Canceled, whatever cause the caller gave.
func ended(ctx context.Context, err error) error {
	cause := context.Cause(ctx)
	if cause == nil {
		return err
	}
	if !errors.As(cause, new(late)) && errors.Is(ctx.Err(), context.Canceled) {
		return context.Canceled
	}
	return cause
}

func unreachable(ctx context.Context, err error) error {
	if err = ended(ctx, err); err == context.Canceled {
		return err
	}
	return fmt.Errorf("%w: %w", ErrUnreachable, err)
}

// redirect returns the address the answer points to, or nil when it points nowhere. Only
// secure addresses on a trusted host pass. Errors name the host alone: the rest may be signed.
func redirect(at *url.URL, answer *http.Response, trusted *regexp.Regexp) (*url.URL, error) {
	switch answer.StatusCode {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
	default:
		return nil, nil
	}
	places := answer.Header.Values("Location")
	if len(places) != 1 {
		return nil, errors.New("GitHub answered with a redirect without one clear address")
	}
	to, err := at.Parse(places[0])
	if err != nil {
		return nil, errors.New("GitHub answered with a redirect to an address that cannot be read")
	}
	host := strings.ToLower(to.Hostname())
	if to.Scheme != "https" || to.User != nil || to.Port() != "" && to.Port() != "443" || !trusted.MatchString(host) {
		return nil, fmt.Errorf("refused a redirect to %q: not a secure address of GitHub that this version knows. Update with the install line: %s", to.Scheme+"://"+to.Host, install)
	}
	return to, nil
}

func status(answer *http.Response) string {
	return strings.TrimSpace(fmt.Sprintf("%d %s", answer.StatusCode, http.StatusText(answer.StatusCode)))
}

// bounded fails with errLarge once more than left bytes have come.
type bounded struct {
	from io.Reader
	left int64
	got  func() // called for every part that arrives, may be nil
}

func (b *bounded) Read(p []byte) (int, error) {
	if int64(len(p)) > b.left+1 {
		p = p[:b.left+1]
	}
	n, err := b.from.Read(p)
	if n > 0 && b.got != nil {
		b.got()
	}
	if b.left -= int64(n); b.left < 0 {
		b.left = 0
		return 0, errLarge
	}
	return n, err
}
