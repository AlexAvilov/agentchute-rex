package chute

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"time"
)

const protocol = 1
const maxRequest = 8 << 20
const updateHost = "protocol mismatch, run agentchute-rex remote HOST PANE again at home"

type greeting struct {
	Version int
	Home    string
}

type request struct {
	Version        int
	Cmd, Arg, Pane string
	Caller         Agent
	Send           sendOptions
}

type answer struct {
	Out, Warnings, Error string
	Offer                bool
}

func (q request) validate() error {
	if q.Version != protocol {
		return errors.New(updateHost)
	}
	if q.Cmd == "ping" {
		return nil
	}
	c := q.Caller
	if !paneID.MatchString(q.Pane) || c.PID <= 1 || c.Started == "" || program(c.Program) == "" || !filepath.IsAbs(c.Dir) {
		return errors.New("invalid remote caller")
	}
	o := q.Send
	switch q.Cmd {
	case "send":
		if !mailID.MatchString(o.ID) || o.By < 0 || o.By >= retention {
			break
		}
		if o.Resend != "" {
			if mailID.MatchString(o.Resend) && o == (sendOptions{ID: o.ID, Resend: o.Resend}) {
				return nil
			}
		} else if o.Body != "" && (o.Target == "") != (o.Reply == "") && (o.Reply == "" || mailID.MatchString(o.Reply)) {
			return nil
		}
	case "nudge":
		if paneID.MatchString(q.Arg) && o == (sendOptions{Target: q.Arg}) {
			return nil
		}
	case "join", "check", "who", "leave":
		if o == (sendOptions{}) {
			return nil
		}
	}
	return errors.New("invalid remote command or options")
}

// A single invocation of the installed program owns the connection. This
// keeps old link processes out of version negotiation and the check handshake.
func (a App) handle(c net.Conn) error {
	defer c.Close()
	a.greeted = time.Now().UTC()
	c.SetDeadline(a.greeted.Add(10 * time.Second))
	enc := json.NewEncoder(c)
	if err := enc.Encode(greeting{protocol, a.hosts[a.origin].Home}); err != nil {
		return err
	}
	var q request
	in := bufio.NewScanner(c)
	in.Buffer(nil, maxRequest)
	var out, warnings bytes.Buffer
	a.Out, a.Err = &out, &warnings
	a.confirm = func() error {
		if err := enc.Encode(answer{Out: out.String(), Offer: true}); err != nil {
			return err
		}
		out.Reset()
		if !in.Scan() || in.Text() != "printed" {
			return errors.New("check was not confirmed")
		}
		return nil
	}
	var err error
	switch {
	case !in.Scan():
		err = errors.New("missing or oversized request")
	case json.Unmarshal(in.Bytes(), &q) != nil:
		err = errors.New("invalid request")
	case time.Since(a.greeted) >= 10*time.Second:
		err = errors.New("expired request")
	default:
		err = q.validate()
		if err == nil && q.Cmd != "ping" {
			a.Pane = q.Pane
			err = a.execute(q, "", nil)
		}
	}
	reply := answer{Out: out.String(), Warnings: warnings.String()}
	if err != nil {
		reply.Error = err.Error()
	}
	return enc.Encode(reply)
}

func (a App) callHome(home string, q request) error {
	q.Version = protocol
	q.Caller.Cwd, q.Caller.GrokHome = "", ""
	if q.Cmd == "send" && q.Send.ID == "" {
		q.Send.ID = newID()
	}
	data, err := json.Marshal(q)
	if err != nil || len(data) >= maxRequest {
		return errors.New("remote request too large")
	}
	c, err := net.DialTimeout("unix", filepath.Join(a.Home, "home.sock"), 3*time.Second)
	unavailable := errors.New("home is not reachable from this machine, nothing was sent or read, try again")
	if err != nil {
		return unavailable
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	in := json.NewDecoder(c)
	var hello greeting
	if in.Decode(&hello) != nil {
		return unavailable
	}
	if hello.Version != protocol {
		return errors.New(updateHost)
	}
	if hello.Home != home {
		return errors.New("wrong home on the remote socket, nothing was sent or read")
	}
	c.SetDeadline(time.Now().Add(10 * time.Second))
	unknown := errors.New("not known whether the request reached home")
	if q.Cmd == "send" {
		unknown = fmt.Errorf("delivery unknown, repeat the same send options with --retry %s", q.Send.ID)
	}
	if n, err := c.Write(append(data, '\n')); err != nil || n != len(data)+1 {
		return unknown
	}
	for {
		var reply answer
		if in.Decode(&reply) != nil {
			return unknown
		}
		if err := writeText(a.Out, reply.Out); err != nil {
			return err
		}
		if err := writeText(a.Err, reply.Warnings); err != nil {
			return err
		}
		if reply.Error != "" {
			return errors.New(reply.Error)
		}
		if !reply.Offer {
			return nil
		}
		if q.Cmd != "check" || writeText(c, "printed\n") != nil {
			return unknown
		}
	}
}

func writeText(out io.Writer, s string) error {
	if s == "" {
		return nil
	}
	n, err := io.WriteString(out, s)
	if err == nil && n != len(s) {
		return io.ErrShortWrite
	}
	return err
}
