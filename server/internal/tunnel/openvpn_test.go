package tunnel

import (
	"bufio"
	"net"
	"strings"
	"testing"
	"time"
)

// A fake openvpn on the other end of the management socket: it sends login events and reads the answers.
func managed(t *testing.T) (*OpenVPN, net.Conn, *bufio.Reader) {
	t.Helper()
	o, err := NewOpenVPN(t.TempDir(), "10.67.0.0/16", 1194)
	if err != nil {
		t.Fatal(err)
	}
	ours, theirs := net.Pipe()
	o.mu.Lock()
	o.conn = ours
	o.mu.Unlock()
	go func() {
		sc := bufio.NewScanner(ours)
		for sc.Scan() {
			o.handle(sc.Text())
		}
	}()
	t.Cleanup(func() { ours.Close(); theirs.Close() })
	return o, theirs, bufio.NewReader(theirs)
}

func login(t *testing.T, c net.Conn, r *bufio.Reader, cid, user, pass string) []string {
	t.Helper()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	_, _ = c.Write([]byte(">CLIENT:CONNECT," + cid + ",0\n>CLIENT:ENV,username=" + user + "\n>CLIENT:ENV,password=" + pass +
		"\n>CLIENT:ENV,untrusted_ip=102.210.173.186\n>CLIENT:ENV,untrusted_port=51234\n>CLIENT:ENV,END\n"))
	var out []string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("no answer: %v (so far %q)", err, out)
		}
		line = strings.TrimSpace(line)
		out = append(out, line)
		if strings.HasPrefix(line, "client-deny") || line == "END" {
			return out
		}
	}
}

func TestOpenVPNLoginGetsItsFixedAddress(t *testing.T) {
	o, c, r := managed(t)
	o.logins = map[string]Login{"syltech-abc": {Password: "s3cret", Address: "10.67.0.7"}}
	got := login(t, c, r, "1", "syltech-abc", "s3cret")
	want := []string{"client-auth 1 0", "ifconfig-push 10.67.0.7 255.255.0.0", "END"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("got %q", got)
	}
	_, _ = c.Write([]byte(">CLIENT:ESTABLISHED,1\n"))
	time.Sleep(50 * time.Millisecond)
	if real := o.Connected()["syltech-abc"]; real != "102.210.173.186:51234" {
		t.Fatalf("connected: %q", real)
	}
}

func TestOpenVPNRefusesWrongPasswordAndUnknownRouter(t *testing.T) {
	o, c, r := managed(t)
	o.logins = map[string]Login{"syltech-abc": {Password: "s3cret", Address: "10.67.0.7"}}
	for _, try := range [][2]string{{"syltech-abc", "wrong"}, {"syltech-zzz", "s3cret"}, {"syltech-abc", ""}} {
		got := login(t, c, r, "2", try[0], try[1])
		if len(got) != 1 || !strings.HasPrefix(got[0], "client-deny 2 0") {
			t.Fatalf("%v: got %q", try, got)
		}
	}
	if len(o.Connected()) != 0 {
		t.Fatal("a refused login counts as connected")
	}
}
