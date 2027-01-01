package release

// The test transport of agentchute-rex. update_fixture_test.go builds the program with this
// file in place of source.go. It answers from files in a folder beside the program it runs in
// and never opens a connection. An ordinary build does not contain it.

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

type fixture struct{ dir string }

func transport() http.RoundTripper {
	program, err := os.Executable()
	if err == nil {
		program, err = filepath.EvalSymlinks(program)
	}
	if err != nil {
		panic(err)
	}
	return fixture{filepath.Join(filepath.Dir(program), "..", "github")}
}

func (f fixture) RoundTrip(r *http.Request) (*http.Response, error) {
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	question := r.Method + " " + r.URL.String()
	f.note(question)
	if r.Method == http.MethodGet {
		f.pause("asset")
	}
	var answers map[string]struct {
		Status         int
		Location, File string
	}
	data, err := os.ReadFile(filepath.Join(f.dir, "answers.json"))
	if err == nil {
		err = json.Unmarshal(data, &answers)
	}
	if err != nil {
		f.note("UNEXPECTED " + err.Error())
		return nil, err
	}
	a, ok := answers[r.URL.String()]
	if !ok {
		f.note("UNEXPECTED " + question)
		return nil, errors.New("the test transport of agentchute-rex has no answer for this address")
	}
	if a.Status == 0 {
		return nil, errors.New("network is unreachable")
	}
	res := &http.Response{StatusCode: a.Status, Header: http.Header{}, Body: http.NoBody, Request: r}
	if a.Location != "" {
		res.Header.Set("Location", a.Location)
	}
	if a.File != "" && r.Method == http.MethodGet {
		body, err := os.Open(filepath.Join(f.dir, a.File))
		if err != nil {
			return nil, err
		}
		info, err := body.Stat()
		if err != nil {
			body.Close()
			return nil, err
		}
		res.Body, res.ContentLength = body, info.Size()
	}
	return res, nil
}

func (f fixture) note(line string) {
	if out, err := os.OpenFile(filepath.Join(f.dir, "requests"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
		io.WriteString(out, line+"\n")
		out.Close()
	}
}

// pause waits while the test holds the program at this point, see stopAt.
func (f fixture) pause(point string) {
	hold := filepath.Join(f.dir, "..", "points", point)
	if _, err := os.Stat(hold); err != nil {
		return
	}
	os.WriteFile(hold+".reached", nil, 0o600)
	for {
		if _, err := os.Stat(hold); err != nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}
