// Package routeros speaks the MikroTik RouterOS API (TCP 8728): length-prefixed words grouped into sentences.
// One command at a time per connection, each with a deadline, so a slow router only ever delays itself.
package routeros

import (
	"bufio"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

var (
	// ErrUnreachable: the router didn't answer (tunnel down, timeout, refused).
	ErrUnreachable = errors.New("router unreachable")
	// ErrAuth: the router answered but refused Syltech's login.
	ErrAuth = errors.New("router refused the login")
)

// Trap is RouterOS saying no to a command, e.g. a menu this router doesn't have.
type Trap struct{ Message string }

func (t *Trap) Error() string { return "router: " + t.Message }

// IsTrap reports whether err is the router refusing a command (as opposed to the connection failing).
func IsTrap(err error) bool {
	var t *Trap
	return errors.As(err, &t)
}

type Row map[string]string

func (r Row) Bool(k string) bool { return r[k] == "true" || r[k] == "yes" }

type Client struct {
	conn    net.Conn
	r       *bufio.Reader
	timeout time.Duration
}

// Dial connects and logs in. Errors are ErrUnreachable or ErrAuth (wrapped with detail).
func Dial(addr, user, password string, timeout time.Duration) (*Client, error) {
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	c := &Client{conn: conn, r: bufio.NewReader(conn), timeout: timeout}
	if err := c.login(user, password); err != nil {
		conn.Close()
		return nil, err
	}
	return c, nil
}

// NewClient wraps an open connection (tests).
func NewClient(conn net.Conn, timeout time.Duration) *Client {
	return &Client{conn: conn, r: bufio.NewReader(conn), timeout: timeout}
}

func (c *Client) Close() error { return c.conn.Close() }

func (c *Client) login(user, password string) error {
	_, done, err := c.run("/login", "=name="+user, "=password="+password)
	if IsTrap(err) {
		return fmt.Errorf("%w: %v", ErrAuth, err)
	}
	if err != nil {
		return err
	}
	// RouterOS before 6.43 answers with a challenge instead: reply with MD5(0 + password + challenge).
	if ch, ok := done["ret"]; ok {
		raw, err := hex.DecodeString(ch)
		if err != nil {
			return fmt.Errorf("%w: bad login challenge", ErrAuth)
		}
		sum := md5.Sum(append(append([]byte{0}, password...), raw...))
		if _, _, err := c.run("/login", "=name="+user, "=response=00"+hex.EncodeToString(sum[:])); err != nil {
			if IsTrap(err) {
				return fmt.Errorf("%w: %v", ErrAuth, err)
			}
			return err
		}
	}
	return nil
}

// Run sends a command (words like "=name=value", "?type=ether", "=count-only=yes") and returns its rows.
func (c *Client) Run(command string, words ...string) ([]Row, error) {
	rows, _, err := c.run(command, words...)
	return rows, err
}

// Print returns every row of a menu, e.g. Print("/interface/ethernet").
func (c *Client) Print(menu string, words ...string) ([]Row, error) {
	return c.Run(menu+"/print", words...)
}

// First returns the menu's first row (empty if none), e.g. First("/system/resource").
func (c *Client) First(menu string) (Row, error) {
	rows, err := c.Print(menu)
	if err != nil || len(rows) == 0 {
		return Row{}, err
	}
	return rows[0], nil
}

// Count asks the router to count a menu's rows itself (cheap even with 10 000 rows).
func (c *Client) Count(menu string) (int, error) {
	_, done, err := c.run(menu+"/print", "=count-only=yes")
	if err != nil {
		return 0, err
	}
	var n int
	_, _ = fmt.Sscan(done["ret"], &n)
	return n, nil
}

func (c *Client) run(command string, words ...string) (rows []Row, done Row, err error) {
	_ = c.conn.SetDeadline(time.Now().Add(c.timeout))
	if err := c.send(append([]string{command}, words...)); err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	var trap *Trap
	for {
		reply, attrs, err := c.read()
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
		}
		switch reply {
		case "!re":
			rows = append(rows, attrs)
		case "!trap":
			if trap == nil {
				trap = &Trap{Message: attrs["message"]}
			}
		case "!fatal":
			return nil, nil, fmt.Errorf("%w: %s", ErrUnreachable, attrs["message"])
		case "!done", "!empty":
			if reply == "!empty" { // RouterOS 7.18+: nothing found, then !done follows
				continue
			}
			if trap != nil {
				return nil, nil, trap
			}
			return rows, attrs, nil
		}
	}
}

func (c *Client) send(words []string) error { return WriteSentence(c.conn, words) }

// WriteSentence writes words as one API sentence (also used by the test router in routerostest).
func WriteSentence(w io.Writer, words []string) error {
	var buf []byte
	for _, word := range words {
		buf = appendLen(buf, len(word))
		buf = append(buf, word...)
	}
	_, err := w.Write(append(buf, 0))
	return err
}

// ReadSentence reads one API sentence as plain words.
func ReadSentence(r *bufio.Reader) ([]string, error) {
	var words []string
	for {
		w, err := readWord(r)
		if err != nil {
			return nil, err
		}
		if w == "" {
			return words, nil
		}
		words = append(words, w)
	}
}

// read returns one sentence: the reply word (!re, !done, ...) and its =key=value attributes.
func (c *Client) read() (string, Row, error) {
	var reply string
	attrs := Row{}
	for {
		w, err := c.word()
		if err != nil {
			return "", nil, err
		}
		if w == "" {
			if reply == "" {
				continue // stray empty sentence
			}
			return reply, attrs, nil
		}
		if reply == "" {
			reply = w
			continue
		}
		if strings.HasPrefix(w, "=") {
			if k, v, ok := strings.Cut(w[1:], "="); ok {
				attrs[k] = v
			}
		} else if strings.HasPrefix(w, ".tag=") {
			attrs[".tag"] = w[5:]
		}
	}
}

func (c *Client) word() (string, error) { return readWord(c.r) }

func readWord(r *bufio.Reader) (string, error) {
	n, err := readLen(r)
	if err != nil || n == 0 {
		return "", err
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", err
	}
	return string(b), nil
}

func appendLen(b []byte, n int) []byte {
	switch {
	case n < 0x80:
		return append(b, byte(n))
	case n < 0x4000:
		return append(b, byte(n>>8)|0x80, byte(n))
	case n < 0x200000:
		return append(b, byte(n>>16)|0xC0, byte(n>>8), byte(n))
	case n < 0x10000000:
		return append(b, byte(n>>24)|0xE0, byte(n>>16), byte(n>>8), byte(n))
	default:
		return append(b, 0xF0, byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
	}
}

func readLen(r *bufio.Reader) (int, error) {
	first, err := r.ReadByte()
	if err != nil {
		return 0, err
	}
	var extra int
	n := int(first)
	switch {
	case first&0x80 == 0:
		return n, nil
	case first&0xC0 == 0x80:
		n, extra = n&0x3F, 1
	case first&0xE0 == 0xC0:
		n, extra = n&0x1F, 2
	case first&0xF0 == 0xE0:
		n, extra = n&0x0F, 3
	default:
		n, extra = 0, 4
	}
	for range extra {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		n = n<<8 | int(b)
	}
	return n, nil
}

// Attrs are the =key=value words of a command, in a stable order (the order given).
type Attrs []string

// A builds Attrs from key, value pairs: A("name", "syltech", "disabled", "no").
func A(kv ...string) Attrs {
	out := make(Attrs, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		out = append(out, "="+kv[i]+"="+kv[i+1])
	}
	return out
}

// Add creates a row in a menu and returns its .id.
func (c *Client) Add(menu string, a Attrs) (string, error) {
	_, done, err := c.run(menu+"/add", a...)
	return done["ret"], err
}

// Set changes a row (id "" for menus without rows, like /ip/dns).
func (c *Client) Set(menu, id string, a Attrs) error {
	words := a
	if id != "" {
		words = append(Attrs{"=.id=" + id}, a...)
	}
	_, err := c.Run(menu+"/set", words...)
	return err
}

func (c *Client) Remove(menu, id string) error {
	_, err := c.Run(menu+"/remove", "=.id="+id)
	return err
}
