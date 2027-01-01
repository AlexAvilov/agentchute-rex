package chute

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/AlexAvilov/agentchute-rex/wake"
)

type App struct {
	Version                         string
	Home, Pane, Instructions, Rules string
	Out, Err                        io.Writer
	Rex                             Rex
	Wake                            func(home, program string, replace bool, args ...string) error
	WakeStatus                      func(home string) error
	Invite                          func(dir, server, id, pane, provider string, pid int) error
	now                             func() time.Time
	hosts                           hosts
	origin                          string // empty for a local pane or the local wake script
	greeted                         time.Time
	confirm                         func() error
}

const usage = `usage: agentchute-rex COMMAND
  init                                        set up this folder
  update                                      get the newest release (run it yourself in a Rex pane)
  join [name]                                 join, or name this pane
  leave                                       opt out until an explicit named join
  send --to NAME|PANE [--ask] [--reply-by 30m] (--body TEXT | --body-file FILE)
  send --reply-to ID (--body TEXT | --body-file FILE)
  send --resend ID                            repeat a sent message
  check [ID]                                  read new mail or reread a message
  who                                         list this team
  nudge PANE                                  mark your unanswered asks new again
  remote [HOST PANE [--program FILE]]         list hosts or invite a remote agent
  remote HOST DIR --remove                    disconnect a remote folder
  remote --help                               show setup steps
  send --retry ID <original send options>     retry an uncertain remote send`

func (a App) Run(args ...string) error {
	began := time.Now()
	if len(args) == 0 {
		return errors.New(usage)
	}
	cmd, args := args[0], args[1:]
	if cmd == "help" || cmd == "-h" || cmd == "--help" {
		_, err := fmt.Fprintln(a.Out, usage)
		return err
	}
	if a.Home == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		a.Home = filepath.Join(home, folder)
	}
	if cmd == "update" || cmd == "refresh" {
		return a.runUpdate(cmd, args)
	}
	if cmd == "init" {
		if len(args) != 0 {
			return errors.New("usage: agentchute-rex init")
		}
		dir, err := os.Getwd()
		if err != nil {
			return err
		}
		return a.setup(dir)
	}

	var err error
	a.hosts, err = readHosts(a.Home)
	if err != nil {
		return err
	}
	switch cmd {
	case "remote", "link", "handle", "watch", "host-setup", "ping", "look":
		os.Unsetenv("OSC7577_TOKEN")
		if cmd != "look" {
			return a.remoteCommand(cmd, args)
		}
		if len(args) < 2 || (args[1] != "scan" && args[1] != "ready" && args[1] != "cued") {
			return errors.New("invalid wake command")
		}
		a.origin, cmd, args = args[0], args[1], args[2:]
		a.Rex, err = a.at(a.origin)
		if err != nil {
			return err
		}
		// An invitation precedes membership. Check the actual executable
		// again, since an exec can preserve both a PID and an old status.
		if cmd == "ready" && len(args) == 2 && paneID.MatchString(args[0]) {
			front, err := a.Rex.Caller(args[0], true)
			if err != nil {
				return err
			}
			if front.Program != args[1] {
				return errors.New("invited agent changed")
			}
			_, err = fmt.Fprintln(a.Out, front.PID)
			return err
		}
	}
	var send sendOptions
	minArgs, maxArgs := 0, 0
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(a.Err)
	switch cmd {
	case "join", "check":
		maxArgs = 1
	case "send":
		// main prints the returned error. Avoid flag's second copy and usage dump.
		fs.SetOutput(io.Discard)
		if err := send.parse(fs, args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				_, err = fmt.Fprintln(a.Out, usage)
			}
			return err
		}
	case "leave", "who", "wake":
	case "adopt", "ready":
		if a.Pane != "" || len(args) != 1 {
			return fmt.Errorf("%s requires the wake script and one pane", cmd)
		}
		a.Pane, args = args[0], nil
	case "nudge", "cued":
		minArgs, maxArgs = 1, 1
	case "scan":
		fs.Bool("json", true, "print JSON")
	default:
		return errors.New(usage)
	}
	if cmd != "send" {
		if err := fs.Parse(args); err != nil {
			return err
		}
		if fs.NArg() < minArgs || fs.NArg() > maxArgs {
			return errors.New(usage)
		}
	}
	if cmd == "nudge" {
		send.Target = fs.Arg(0)
		if !paneID.MatchString(send.Target) {
			return errors.New("nudge requires a pane ID (block:...), see who")
		}
	}
	if cmd == "wake" {
		if err := privateDir(a.Home); err != nil {
			return err
		}
		// A takeover waiter only replaces the local script. In particular,
		// an update must not restart a stopped link and contact its host.
		if !wake.IsWaiter() {
			if wake.FromConfig() {
				if err := acknowledgeReload(a.Home, began); err != nil {
					fmt.Fprintln(a.Err, "Could not clear the reload reminder:", err)
				}
			}
			a.startLinks(true)
		}
		return a.startWake(true)
	}
	// The conversation can change in place. Never pass the terminal token to subprocesses.
	var token string
	if cmd == "join" || cmd == "check" || cmd == "send" {
		token = os.Getenv("OSC7577_TOKEN")
	}
	os.Unsetenv("OSC7577_TOKEN")
	var caller Agent
	var observed os.FileInfo
	if cmd != "scan" && cmd != "cued" {
		if !paneID.MatchString(a.Pane) {
			return errors.New("a Rex pane is required")
		}
		wake := cmd == "adopt" || cmd == "ready"
		if cmd == "adopt" {
			observed, err = os.Lstat(filepath.Join(a.Home, "panes", a.Pane))
			if err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		caller, err = a.Rex.Caller(a.Pane, wake)
		if wake && errors.Is(err, errNoAgent) {
			if cmd == "ready" {
				_, err := fmt.Fprintln(a.Out, 0)
				return err
			}
			return nil
		}
		if err != nil {
			return err
		}
		if cmd == "adopt" {
			if state, err := a.Rex.State(a.Pane); err != nil || (state != "idle" && state != "done") {
				return nil
			}
		}
		if cmd != "ready" {
			caller.nameDefaults()
			if caller.PID > 1 {
				caller.startFlags(processArgs(caller.PID))
			}
		}
	}
	q := request{Cmd: cmd, Arg: fs.Arg(0), Pane: a.Pane, Caller: caller, Send: send}
	if caller.PID > 1 && cmd != "ready" {
		away, err := a.route(&q)
		if err != nil {
			return err
		}
		if away != "" {
			if cmd == "adopt" {
				return nil
			}
			return a.callHome(away, q)
		}
	}
	if send.ID != "" {
		return errors.New("--retry is for remote sends only")
	}
	return a.execute(q, token, observed)
}

// Both ends enter here with parsed options and a verified caller. Only the
// process inside the pane may read a body file, inspect ps or report a resume.
func (a App) execute(q request, token string, observed os.FileInfo) error {
	cmd, arg, send, caller := q.Cmd, q.Arg, q.Send, q.Caller
	s := store{home: a.Home, warn: a.Err, host: a.origin}
	var err error
	source := a.Rex
	if a.origin != "" && !a.greeted.IsZero() && (cmd == "join" || cmd == "send" && send.Target != "" && !paneID.MatchString(send.Target)) {
		source, err = a.at(a.origin)
		if err != nil {
			return err
		}
		if cmd == "join" {
			front, e := source.Caller(a.Pane, true)
			if e != nil || front.PID != caller.PID || front.Program != caller.Program {
				return errors.New("remote agent changed before join")
			}
		}
	}
	if a.now == nil {
		a.now = time.Now
	}
	var scanStart time.Time
	if cmd == "scan" {
		scanStart = a.now()
	}
	if cmd == "scan" || (cmd == "send" && send.Target != "" && !paneID.MatchString(send.Target)) {
		s.windows, err = source.Windows()
		if err != nil && cmd == "scan" {
			return err
		}
	}

	// A slow reader serializes only its own pane, never the whole store.
	if cmd == "check" {
		reader, err := lockFile(a.Home, a.Pane+".lock")
		if err != nil {
			return err
		}
		defer reader.Close()
	}
	var rename bool
	var target *member
	var receipt string
	err = locked(a.Home, func() error {
		// Joins replace the pointer atomically. Discard observations that
		// predate a concurrent join, leave or move.
		if cmd == "adopt" {
			current, err := os.Lstat(s.pointerPath(a.Pane))
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			if (current == nil) != (observed == nil) || (current != nil && !os.SameFile(current, observed)) {
				return nil
			}
		}
		s.now = a.now().UTC()
		if err := s.load(cmd == "scan"); err != nil {
			return err
		}
		me := s.members[a.Pane]
		if cmd != "scan" && cmd != "cued" {
			if p, ok := s.pointers[a.Pane]; ok && p.Host != a.origin {
				return errors.New("pane belongs to another host")
			}
			if me != nil && me.Host != a.origin {
				return errors.New("pane belongs to another host")
			}
		}
		if !a.greeted.IsZero() {
			if err := a.authorize(&s, q); err != nil {
				return err
			}
		}
		switch cmd {
		case "scan":
			return s.scan(a.Out, scanStart)
		case "cued":
			return s.cued(arg)
		case "leave":
			// An unavailable team can come back. Record the opt-out locally.
			if p := s.pointers[a.Pane]; p.active() && s.blocked[p.Team] != nil {
				p.Left = true
				if err := save(s.pointerPath(a.Pane), p); err != nil {
					return err
				}
				return a.left(p.Team)
			}
		case "ready":
			pid := 0
			if me.inFront(caller) && caller.PID > 1 && s.eligible(me).Pane != "" {
				pid = caller.PID
			}
			_, err := fmt.Fprintln(a.Out, pid)
			return err
		}
		var explicit, previous string
		if cmd == "join" {
			explicit = arg
		}
		if me != nil {
			previous = me.Name
		}
		if a.origin == "" || cmd == "join" {
			me, err = s.syncMember(a.Pane, caller, explicit)
		}
		if err != nil {
			return err
		}
		if me == nil {
			p := s.pointers[a.Pane]
			switch cmd {
			case "adopt":
				if p.Outside == "" {
					return nil
				}
				if err := os.Remove(s.pointerPath(a.Pane)); err != nil {
					return err
				}
				_, err := fmt.Fprintf(a.Out, "left team %q after starting outside the team in %q\n", p.Team, p.Outside)
				return err
			case "join":
				if p.Left && explicit == "" {
					return errors.New("a person took this pane out of the team. Do not rejoin unless a person asks")
				}
				return fmt.Errorf("run agentchute-rex init in %q first", caller.Dir)
			}
			return errors.New("pane is not joined")
		}
		rename = cmd != "leave" && (cmd == "join" || previous != me.Name)
		switch cmd {
		case "leave":
			if err := s.remove(me, pointer{Team: me.Team, Left: true, Host: a.origin, Changed: s.now}); err != nil {
				return err
			}
			return a.left(me.Team)
		case "send", "nudge":
			receipt, err = s.receipt(me, send)
			if err != nil || receipt != "" {
				return err
			}
			target, err = s.destination(me, send)
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	me := s.members[a.Pane]
	if rename {
		if cmd == "adopt" {
			fmt.Fprintln(a.Out, "joined as", me.Name)
			return source.Rename(a.Pane, me.Name)
		}
		if err := source.Rename(a.Pane, me.Name); err != nil {
			fmt.Fprintln(a.Err, "Rex rename:", err)
		}
	}
	switch cmd {
	case "send", "nudge":
		if receipt != "" {
			_, err := io.WriteString(a.Out, receipt)
			return err
		}
		if err := a.deliver(me, target, caller, s.windows, send, cmd == "nudge"); err != nil {
			return err
		}
	case "who":
		return a.who(&s)
	case "join":
		if err := s.joined(me, a.Out); err != nil {
			return err
		}
		if a.origin != "" {
			_, err = io.WriteString(a.Out, a.Instructions)
			return err
		}
	case "check":
		if err := s.check(me, arg, a.Out, a.confirm); err != nil {
			return err
		}
		if me.Cues != 0 || me.CueID != "" {
			if err := s.resetAfterCheck(me); err != nil {
				return err
			}
		}
	}
	if token != "" {
		if caller.Cwd != "" {
			caller.Dir = caller.Cwd
		}
		if argv := caller.resumeCommand(); argv[2] != "" {
			if err := caller.reportResume(argv, token); err != nil {
				fmt.Fprintln(a.Err, "Rex resume:", err)
			}
		}
	}
	if a.origin == "" && (cmd == "join" || cmd == "send") {
		a.startLinks(false)
		// Only the explicit wake command may start a script for the first time.
		if fi, err := os.Lstat(filepath.Join(a.Home, "wake.lua")); err == nil && fi.Mode().IsRegular() {
			if err := a.startWake(false); err != nil {
				fmt.Fprintln(a.Err, "wake:", err)
			}
		}
	}
	return nil
}

// Probe Rex without holding the store lock, then resolve the address again
// under the lock. Never redirect a send to a different pane during the probe.
func (a App) deliver(sender, target *member, caller Agent, windows map[string]string, o sendOptions, nudge bool) error {
	r, err := a.at(target.Host)
	var front Agent
	if err == nil {
		front, err = r.Caller(target.Pane, true)
	}
	offline := target.Host != "" && transportError(err)
	absent := errors.Is(err, errNoAgent)
	if err != nil && !absent && !offline {
		return fmt.Errorf("cannot verify receiving pane %s, check who and retry", target.Pane)
	}
	var out string
	err = locked(a.Home, func() error {
		s := store{home: a.Home, warn: a.Err, windows: windows, now: a.now().UTC()}
		if err := s.load(false); err != nil {
			return err
		}
		me := s.members[sender.Pane]
		if !me.matches(caller) || me.Address != sender.Address || me.Host != sender.Host || (me.Host != "" && s.pointers[me.Pane].Changed.After(a.greeted)) {
			return errors.New("sender changed during delivery, retry")
		}
		out, err = s.receipt(me, o)
		if err != nil || out != "" {
			return err
		}
		dst, err := s.destination(me, o)
		if err != nil {
			return err
		}
		if dst.Host != target.Host || dst.Address != target.Address || dst.PID != target.PID || dst.Started != target.Started || dst.Program != target.Program {
			return errors.New("recipient changed during delivery, retry")
		}
		note := ""
		if offline {
			note = " (stored at home, host not reachable now)"
		} else if absent {
			note = " (no agent in that pane now)"
		} else if dst.Host != "" {
			if !dst.inFront(front) {
				return errors.New("remote agent changed, ask it to join again")
			}
		} else if team, err := s.teamFor(dst, front); err != nil {
			return err
		} else if team != dst.Team {
			return fmt.Errorf("pane changed teams: %s", dst.Pane)
		}
		if nudge {
			return s.nudge(me, dst, a.Out)
		}
		format := func(id string) string { return fmt.Sprintf("Sent %s to %s (%s)%s\n", id, dst.Name, dst.Pane, note) }
		if o.ID != "" {
			out = format(o.ID)
		}
		msg, err := s.send(me, dst, o, out)
		if err == nil {
			out = format(msg.ID)
		}
		return err
	})
	if err != nil || nudge {
		return err
	}
	_, err = io.WriteString(a.Out, out)
	return err
}

func (a App) left(team string) error {
	_, err := fmt.Fprintf(a.Out, "Left team %q. Do not rejoin unless a person asks.\n", team)
	return err
}

// Join and send leave a running script alone. The wake command replaces it.
func (a App) startWake(replace bool) error {
	if a.Wake == nil {
		return errors.New("wake unavailable")
	}
	path, err := os.Executable()
	if err != nil {
		return err
	}
	return a.Wake(a.Home, path, replace)
}
