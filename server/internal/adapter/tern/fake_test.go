package tern

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test binary stands in for tern when TERN_FAKE names a folder, which
// holds what the daemon would know:
//
//	world.json   sessions and panes, changed by new, rename, close and kill
//	events       lines added to the event stream
//	screen.N     what every pane shows after N send commands
//	down         there while no daemon runs
//	calls        each command's arguments
func TestMain(m *testing.M) {
	if dir := os.Getenv("TERN_FAKE"); dir != "" {
		os.Exit(fakeTern(dir, os.Args[1:]))
	}
	os.Exit(m.Run())
}

type fakePane struct {
	Pane    int64    `json:"pane"`
	Args    []string `json:"args"`
	Exited  *int     `json:"exited"`
	Title   string   `json:"title"`
	Quiet   int64    `json:"quiet_ms"`
	Session int64    `json:"-"`
	// State, Outcome, PID and Front are the fake's own: the last status, the
	// process the pane runs and the one in its foreground.
	State   string `json:"state,omitempty"`
	Outcome string `json:"outcome,omitempty"`
	PID     int    `json:"pid,omitempty"`
	Front   int    `json:"front,omitempty"`
}

type fakeBlock struct {
	ID      int64  `json:"id"`
	Command string `json:"command"`
}

type fakeTab struct {
	Blocks []fakeBlock `json:"blocks"`
}

type fakeSession struct {
	ID     int64      `json:"id"`
	Name   string     `json:"name"`
	Tabs   []fakeTab  `json:"tabs"`
	Parked []struct{} `json:"parked"`
}

type world struct {
	Sessions []fakeSession `json:"sessions"`
	Panes    []fakePane    `json:"panes"`
}

func readWorld(dir string) world {
	var w world
	data, _ := os.ReadFile(filepath.Join(dir, "world.json"))
	_ = json.Unmarshal(data, &w)
	return w
}

func writeWorld(dir string, w world) {
	data, _ := json.Marshal(w)
	tmp := filepath.Join(dir, fmt.Sprintf("world.%d.tmp", os.Getpid()))
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		panic(err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, "world.json")); err != nil {
		panic(err)
	}
}

func appendLine(path, line string) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	fmt.Fprintln(f, line)
}

func fakeTern(dir string, args []string) int {
	call, _ := json.Marshal(append(args, "TERN_PANE="+os.Getenv("TERN_PANE")))
	if args[0] != "inspect" && args[0] != "events" && args[0] != "capture" {
		appendLine(filepath.Join(dir, "calls"), string(call))
	}
	down := filepath.Join(dir, "down")
	if args[0] == "daemon" {
		_ = os.Remove(down)
		return 0
	}
	isDown := func() bool { _, err := os.Stat(down); return err == nil }
	if isDown() {
		fmt.Fprintf(os.Stderr, "tern %s: no Tern is running\n", args[0])
		return 1
	}
	if text, err := os.ReadFile(filepath.Join(dir, args[0]+".err")); err == nil {
		os.Stderr.Write(text)
		return 1
	}
	w := readWorld(dir)
	id := func(i int) int64 { n, _ := strconv.ParseInt(args[i], 10, 64); return n }
	pane := func(id int64) *fakePane {
		for i := range w.Panes {
			if w.Panes[i].Pane == id {
				return &w.Panes[i]
			}
		}
		return nil
	}
	switch args[0] {
	case "inspect":
		for i, p := range w.Panes {
			if p.PID != 0 && syscall.Kill(p.PID, 0) != nil && p.Exited == nil {
				w.Panes[i].Exited = new(int)
			}
		}
		_ = json.NewEncoder(os.Stdout).Encode(w)
	case "events":
		return fakeEvents(dir, w, args[len(args)-1], isDown)
	case "new":
		made := int64(len(w.Panes)+1) * 100
		command := strings.Join(args[slices.Index(args, "--")+1:], " ")
		w.Sessions = append(w.Sessions, fakeSession{ID: made + 1, Name: args[2], Tabs: []fakeTab{{[]fakeBlock{{made + 3, command}}}}})
		w.Panes = append(w.Panes, fakePane{Pane: made + 3, Args: []string{"-c", command}, State: "idle"})
		writeWorld(dir, w)
		fmt.Printf(`{"session":%d,"tab":%d,"block":%d}`, made+1, made+2, made+3)
	case "rename":
		for i := range w.Sessions {
			if w.Sessions[i].ID == id(1) {
				w.Sessions[i].Name = args[2]
			}
		}
		writeWorld(dir, w)
	case "kill":
		w.Sessions = slices.DeleteFunc(w.Sessions, func(s fakeSession) bool {
			if s.ID != id(2) {
				return false
			}
			for _, tab := range s.Tabs {
				for _, b := range tab.Blocks {
					w.Panes = slices.DeleteFunc(w.Panes, func(p fakePane) bool { return p.Pane == b.ID })
				}
			}
			return true
		})
		writeWorld(dir, w)
	case "close":
		w.Panes = slices.DeleteFunc(w.Panes, func(p fakePane) bool { return p.Pane == id(1) })
		writeWorld(dir, w)
	case "process":
		p := pane(id(1))
		if p == nil || p.PID == 0 {
			fmt.Print(`{"child":null,"group":null,"foreground":null}`)
			break
		}
		fmt.Printf(`{"child":{"pid":%d},"group":%d,"foreground":{"pid":%d}}`, p.PID, p.PID, max(p.PID, p.Front))
	case "capture":
		for n := sends(dir); n >= 0; n-- {
			if text, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("screen.%d", n))); err == nil {
				os.Stdout.Write(text)
				break
			}
		}
	}
	return 0
}

func sends(dir string) int {
	data, _ := os.ReadFile(filepath.Join(dir, "calls"))
	return strings.Count(string(data), `["send"`)
}

// fakeEvents prints the state of every running pane, then what is added to
// the events file, until the daemon goes down or the reader kills it.
func fakeEvents(dir string, w world, kinds string, isDown func() bool) int {
	path := filepath.Join(dir, "events")
	f, err := os.Open(path)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if _, err := f.Seek(0, 2); err != nil {
		panic(err)
	}
	for _, p := range readWorld(dir).Panes {
		if p.Exited == nil {
			fmt.Println(statusLine(p.Pane, p.State, p.Outcome))
		}
	}
	lines := bufio.NewReader(f)
	line := ""
	for !isDown() {
		part, err := lines.ReadString('\n')
		if line += part; err != nil {
			time.Sleep(2 * time.Millisecond)
			continue
		}
		var e event
		if json.Unmarshal([]byte(line), &e) == nil && slices.Contains(strings.Split(kinds, ","), e.Event) {
			fmt.Print(line)
		}
		line = ""
	}
	return 0
}

func statusLine(pane int64, state, outcome string) string {
	line := fmt.Sprintf(`{"event":"status_changed","pane":%d,"state":%q`, pane, state)
	if outcome != "" {
		line += fmt.Sprintf(`,"outcome":%q`, outcome)
	}
	return line + "}"
}

// fake is the test's side of the stand-in.
type fake struct {
	t   *testing.T
	dir string
}

func newFake(t *testing.T) (*fake, *Adapter) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "tern")
	// Under -race every process would wait a second before it exits.
	script := fmt.Sprintf("#!/bin/sh\nGORACE=atexit_sleep_ms=0 TERN_FAKE='%s' exec '%s' \"$@\"\n", dir, exe)
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	f := &fake{t: t, dir: dir}
	f.set("events", "")
	writeWorld(dir, world{Sessions: []fakeSession{}, Panes: []fakePane{}})
	a := New(map[string][]string{"pi": {"env", "PATH=/opt/node/bin", "/opt/node/bin/pi"}}, nil)
	a.Bin, a.Runner = bin, "runner-1"
	a.Retry, a.MaxRetry, a.Look, a.Grace = 20*time.Millisecond, 40*time.Millisecond, 30*time.Millisecond, 400*time.Millisecond
	return f, a
}

func (f *fake) set(name, content string) {
	f.t.Helper()
	tmp := filepath.Join(f.dir, name+".new")
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(f.dir, name)); err != nil {
		f.t.Fatal(err)
	}
}

// calls are the commands that change something, each as one line; the pane
// it was pointed at comes last when there was one.
func (f *fake) calls() []string {
	data, _ := os.ReadFile(filepath.Join(f.dir, "calls"))
	var out []string
	for line := range strings.Lines(string(data)) {
		var args []string
		if err := json.Unmarshal([]byte(line), &args); err != nil {
			f.t.Fatal(err)
		}
		if last := len(args) - 1; args[last] == "TERN_PANE=" {
			args = args[:last]
		}
		out = append(out, strings.Join(args, " "))
	}
	return out
}

// add puts a session with one pane there, as another runner, an earlier run
// or a person would have made it.
func (f *fake) add(name string, p fakePane, command string) fakePane {
	w := readWorld(f.dir)
	p.Pane = int64(len(w.Panes)+1)*100 + 3
	if p.Args == nil {
		p.Args = []string{"-c", command}
	}
	w.Sessions = append(w.Sessions, fakeSession{ID: p.Pane - 2, Name: name, Tabs: []fakeTab{{[]fakeBlock{{p.Pane, command}}}}})
	w.Panes = append(w.Panes, p)
	writeWorld(f.dir, w)
	return p
}

// change updates a pane without an event.
func (f *fake) change(pane int64, change func(*fakePane)) {
	w := readWorld(f.dir)
	for i := range w.Panes {
		if w.Panes[i].Pane == pane {
			change(&w.Panes[i])
		}
	}
	writeWorld(f.dir, w)
}

func (f *fake) status(pane int64, state, outcome string) {
	f.change(pane, func(p *fakePane) { p.State, p.Outcome = state, outcome })
	appendLine(filepath.Join(f.dir, "events"), statusLine(pane, state, outcome))
}

func (f *fake) title(pane int64, title string) {
	f.change(pane, func(p *fakePane) { p.Title = title })
	line, _ := json.Marshal(event{Event: "title_changed", Pane: pane, Title: title})
	appendLine(filepath.Join(f.dir, "events"), string(line))
}

func (f *fake) exit(pane int64, status int) {
	f.change(pane, func(p *fakePane) { p.Exited = &status })
	appendLine(filepath.Join(f.dir, "events"), fmt.Sprintf(`{"event":"pane_exited","pane":%d,"status":%d}`, pane, status))
}

func (f *fake) names() []string {
	var names []string
	for _, s := range readWorld(f.dir).Sessions {
		names = append(names, s.Name)
	}
	return names
}
