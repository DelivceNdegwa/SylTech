package tunnel

// OpenVPN hub for RouterOS 6 routers (they can't run WireGuard). The openvpn process is a child of syld and is
// driven over its management socket with management-client-auth: each login arrives here, is checked against
// the routers held in memory, and is answered with the router's fixed tunnel address. No auth script, no users
// file, no per-router address files.

import (
	"bufio"
	"context"
	"crypto/subtle"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Login is one RouterOS 6 router allowed on the hub.
type Login struct {
	Password string
	Address  string // its fixed tunnel address, e.g. 10.67.0.7
}

type OpenVPN struct {
	dir    string
	subnet netip.Prefix
	port   int

	mu      sync.Mutex
	logins  map[string]Login     // username -> login
	clients map[string]*ovClient // CID -> client
	conn    net.Conn

	cid, kid string            // the login being read from the management socket (one reader goroutine)
	env      map[string]string // its ENV lines
}

type ovClient struct {
	user, real string
	up         bool
}

func NewOpenVPN(dir, subnet string, port int) (*OpenVPN, error) {
	p, err := netip.ParsePrefix(subnet)
	if err != nil {
		return nil, err
	}
	return &OpenVPN{dir: dir, subnet: p.Masked(), port: port, logins: map[string]Login{}, clients: map[string]*ovClient{}}, nil
}

// SetLogins replaces the allowed routers. Sessions whose login is gone or changed are dropped.
func (o *OpenVPN) SetLogins(l map[string]Login) {
	o.mu.Lock()
	old := o.logins
	o.logins = l
	var kick []string
	for cid, c := range o.clients {
		if n, ok := l[c.user]; !ok || n != old[c.user] {
			kick = append(kick, cid)
		}
	}
	o.mu.Unlock()
	for _, cid := range kick {
		o.send("client-kill " + cid)
	}
}

// Connected returns username -> real address (ip:port) of every router connected right now.
func (o *OpenVPN) Connected() map[string]string {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make(map[string]string, len(o.clients))
	for _, c := range o.clients {
		if c.up {
			out[c.user] = c.real
		}
	}
	return out
}

func (o *OpenVPN) mask() string {
	m := net.CIDRMask(o.subnet.Bits(), 32)
	return net.IP(m).String()
}

// Run writes the config, keeps openvpn running and stays on its management socket until ctx ends.
func (o *OpenVPN) Run(ctx context.Context) error {
	if err := o.prepare(); err != nil {
		return err
	}
	sock := filepath.Join(o.dir, "mgmt.sock")
	for backoff := time.Second; ctx.Err() == nil; {
		_ = os.Remove(sock)
		cmd := exec.CommandContext(ctx, "openvpn", "--config", filepath.Join(o.dir, "server.conf"))
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		start := time.Now()
		if err := cmd.Start(); err != nil {
			return fmt.Errorf("openvpn: %w", err)
		}
		go o.manage(ctx, sock)
		err := cmd.Wait()
		if ctx.Err() != nil {
			return nil
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		slog.Error("openvpn exited, restarting", "err", err, "in", backoff)
		time.Sleep(backoff)
		backoff = min(backoff*2, 30*time.Second)
	}
	return nil
}

func (o *OpenVPN) prepare() error {
	if err := os.MkdirAll(o.dir, 0o700); err != nil {
		return err
	}
	key, crt, dh := filepath.Join(o.dir, "server.key"), filepath.Join(o.dir, "server.crt"), filepath.Join(o.dir, "dh.pem")
	if _, err := os.Stat(key); err != nil {
		// RouterOS 6 can't check the certificate against a CA, so a fresh self-signed one per start is enough.
		// Diffie-Hellman uses the standard RFC 7919 group (no slow generation).
		for _, args := range [][]string{
			{"req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "3650", "-subj", "/CN=syltech-hub", "-keyout", key, "-out", crt},
			{"genpkey", "-genparam", "-algorithm", "DH", "-pkeyopt", "group:ffdhe2048", "-out", dh},
		} {
			if out, err := exec.Command("openssl", args...).CombinedOutput(); err != nil {
				return fmt.Errorf("openssl: %v: %s", err, out)
			}
		}
	}
	conf := fmt.Sprintf(`port %d
proto tcp-server
dev tun-syltech
dev-type tun
topology subnet
server %s %s
ca %s
cert %s
key %s
dh %s
# RouterOS 6: username and password, no client certificate, fixed AES-256-CBC + SHA1
verify-client-cert none
username-as-common-name
management %s unix
management-client-auth
data-ciphers AES-256-CBC:AES-128-CBC:AES-256-GCM
data-ciphers-fallback AES-256-CBC
auth SHA1
tls-version-min 1.0
tls-cipher DEFAULT:@SECLEVEL=0
keepalive 10 60
persist-key
persist-tun
verb 3
`, o.port, o.subnet.Addr(), o.mask(), crt, crt, key, dh, filepath.Join(o.dir, "mgmt.sock"))
	return os.WriteFile(filepath.Join(o.dir, "server.conf"), []byte(conf), 0o600)
}

func (o *OpenVPN) send(line string) {
	o.mu.Lock()
	c := o.conn
	o.mu.Unlock()
	if c != nil {
		_ = c.SetWriteDeadline(time.Now().Add(2 * time.Second))
		_, _ = c.Write([]byte(line + "\n"))
	}
}

func (o *OpenVPN) manage(ctx context.Context, sock string) {
	var conn net.Conn
	for i := 0; i < 50 && ctx.Err() == nil; i++ {
		var err error
		if conn, err = net.Dial("unix", sock); err == nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if conn == nil {
		slog.Error("openvpn management socket never came up")
		return
	}
	defer conn.Close()
	o.mu.Lock()
	o.conn, o.clients = conn, map[string]*ovClient{}
	o.mu.Unlock()
	slog.Info("OpenVPN hub up", "subnet", o.subnet, "port", o.port)

	sc := bufio.NewScanner(conn)
	for sc.Scan() {
		o.handle(sc.Text())
	}
	o.mu.Lock()
	o.conn = nil
	o.mu.Unlock()
}

// handle reads one line from the management socket. A login arrives as CONNECT (or REAUTH), then ENV lines,
// then ENV,END, which is when it is answered.
func (o *OpenVPN) handle(line string) {
	switch {
	case strings.HasPrefix(line, ">CLIENT:CONNECT,"), strings.HasPrefix(line, ">CLIENT:REAUTH,"):
		f := strings.Split(line[strings.Index(line, ",")+1:], ",")
		o.cid, o.kid, o.env = f[0], f[min(1, len(f)-1)], map[string]string{}
	case strings.HasPrefix(line, ">CLIENT:ESTABLISHED,"):
		o.mu.Lock()
		if c := o.clients[strings.TrimPrefix(line, ">CLIENT:ESTABLISHED,")]; c != nil {
			c.up = true
		}
		o.mu.Unlock()
		o.cid = ""
	case strings.HasPrefix(line, ">CLIENT:DISCONNECT,"):
		o.mu.Lock()
		delete(o.clients, strings.TrimPrefix(line, ">CLIENT:DISCONNECT,"))
		o.mu.Unlock()
		o.cid = ""
	case strings.HasPrefix(line, ">CLIENT:ENV,END"):
		if o.cid != "" {
			o.answer(o.cid, o.kid, o.env)
			o.cid = ""
		}
	case strings.HasPrefix(line, ">CLIENT:ENV,"):
		if k, v, ok := strings.Cut(strings.TrimPrefix(line, ">CLIENT:ENV,"), "="); ok && o.env != nil {
			o.env[k] = v
		}
	}
}

// answer allows a login whose password matches, with its fixed address, and refuses everything else.
func (o *OpenVPN) answer(cid, kid string, env map[string]string) {
	user := env["username"]
	o.mu.Lock()
	l, ok := o.logins[user]
	o.mu.Unlock()
	if !ok || l.Password == "" || subtle.ConstantTimeCompare([]byte(l.Password), []byte(env["password"])) != 1 {
		o.send(fmt.Sprintf(`client-deny %s %s "login refused"`, cid, kid))
		return
	}
	real := env["untrusted_ip"]
	if p := env["untrusted_port"]; p != "" {
		real = net.JoinHostPort(real, p)
	}
	o.mu.Lock()
	o.clients[cid] = &ovClient{user: user, real: real}
	o.mu.Unlock()
	o.send(fmt.Sprintf("client-auth %s %s\nifconfig-push %s %s\nEND", cid, kid, l.Address, o.mask()))
}
