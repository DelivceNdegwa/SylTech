// Package routerostest is a pretend MikroTik for tests: it answers RouterOS API commands from tables.
package routerostest

import (
	"bufio"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"

	"syltech/internal/routeros"
)

type Router struct {
	User, Password string
	Menus          map[string][]routeros.Row // "/system/resource/print" -> rows
	Counts         map[string]int            // "/ppp/active/print" -> count-only answer
	Missing        map[string]bool           // commands that trap ("no such command prefix")
	// OnAdd runs after a row is added (e.g. a new hotspot writes its pages into /file).
	OnAdd func(f *Router, menu string, row routeros.Row)

	mu     sync.Mutex
	seen   []string
	nextID int
}

// Rows returns a menu's current rows, e.g. Rows("/ip/hotspot").
func (f *Router) Rows(menu string) []routeros.Row {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]routeros.Row(nil), f.Menus[menu+"/print"]...)
}

// Put adds a row directly (no command), e.g. a file the router wrote by itself.
func (f *Router) Put(menu string, row routeros.Row) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	if row[".id"] == "" {
		row[".id"] = "*" + strconv.Itoa(1000+f.nextID) // clear of the ids tests preset
	}
	f.Menus[menu+"/print"] = append(f.Menus[menu+"/print"], row)
}

// Seen returns every command received so far (with their =key=value words), in order.
func (f *Router) Seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.seen...)
}

// Listen serves the fake on a free local port and returns its address.
func (f *Router) Listen(t testing.TB) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go f.serve(conn)
		}
	}()
	return l.Addr().String()
}

func (f *Router) serve(conn net.Conn) {
	defer conn.Close()
	r := bufio.NewReader(conn)
	reply := func(words ...string) { _ = routeros.WriteSentence(conn, words) }
	for {
		words, err := routeros.ReadSentence(r)
		if err != nil || len(words) == 0 {
			return
		}
		cmd, args := words[0], map[string]string{}
		for _, w := range words[1:] {
			if k, v, ok := strings.Cut(strings.TrimPrefix(w, "="), "="); ok {
				args[k] = v
			}
		}
		if cmd != "/login" {
			f.mu.Lock()
			f.seen = append(f.seen, strings.Join(words, " "))
			f.mu.Unlock()
		}
		switch {
		case cmd == "/login":
			if args["name"] == f.User && args["password"] == f.Password {
				reply("!done")
			} else {
				reply("!trap", "=message=invalid user name or password (6)")
				reply("!done")
			}
		case f.Missing[cmd]:
			reply("!trap", "=message=no such command prefix")
			reply("!done")
		case strings.HasSuffix(cmd, "/add"):
			menu := strings.TrimSuffix(cmd, "/add")
			row := routeros.Row{}
			for k, v := range args {
				row[k] = v
			}
			f.Put(menu, row)
			if f.OnAdd != nil {
				f.OnAdd(f, menu, row)
			}
			reply("!done", "=ret="+row[".id"])
		case strings.HasSuffix(cmd, "/set"):
			menu := strings.TrimSuffix(cmd, "/set") + "/print"
			f.mu.Lock()
			rows := f.Menus[menu]
			if args[".id"] == "" && len(rows) == 0 {
				rows = []routeros.Row{{}}
			}
			for _, r := range rows {
				if args[".id"] == "" || r[".id"] == args[".id"] {
					for k, v := range args {
						if k != ".id" {
							r[k] = v
						}
					}
				}
			}
			f.Menus[menu] = rows
			f.mu.Unlock()
			reply("!done")
		case strings.HasSuffix(cmd, "/unset"):
			menu := strings.TrimSuffix(cmd, "/unset") + "/print"
			f.mu.Lock()
			for _, r := range f.Menus[menu] {
				if r[".id"] == args[".id"] {
					delete(r, args["value-name"])
				}
			}
			f.mu.Unlock()
			reply("!done")
		case strings.HasSuffix(cmd, "/remove"):
			menu := strings.TrimSuffix(cmd, "/remove") + "/print"
			f.mu.Lock()
			var keep []routeros.Row
			trapped := false
			for _, r := range f.Menus[menu] {
				if r[".id"] == args[".id"] {
					if r["dynamic"] == "true" {
						trapped, keep = true, append(keep, r)
					}
					continue
				}
				keep = append(keep, r)
			}
			f.Menus[menu] = keep
			f.mu.Unlock()
			if trapped {
				reply("!trap", "=message=failure: can not remove dynamic object")
			}
			reply("!done")
		case args["count-only"] == "yes":
			reply("!done", "=ret="+strconv.Itoa(f.Counts[cmd]))
		default:
			f.mu.Lock()
			rows := append([]routeros.Row(nil), f.Menus[cmd]...)
			f.mu.Unlock()
			for _, row := range rows {
				s := []string{"!re"}
				for k, v := range row {
					s = append(s, "="+k+"="+v)
				}
				reply(s...)
			}
			reply("!done")
		}
	}
}
