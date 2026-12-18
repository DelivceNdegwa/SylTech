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

	mu   sync.Mutex
	seen []string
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
		case args["count-only"] == "yes":
			reply("!done", "=ret="+strconv.Itoa(f.Counts[cmd]))
		default:
			for _, row := range f.Menus[cmd] {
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
