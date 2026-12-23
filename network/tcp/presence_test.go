package tcp

import (
	"bufio"
	"io"
	"net"
	"testing"
	"time"
)

// Nobody learns whether Say runs here: a first line that is no call (PING,
// before protocol 25) gets not a word, and takes no line.
func TestNoPresence(t *testing.T) {
	for _, line := range []string{"PING\n", "HI\n", "HELLO\n"} {
		owner := &callOwner{}
		local, remote := net.Pipe()
		go serverHandleIncoming(&framedConn{Conn: remote}, owner, nil, ringTest, nil, nil)
		local.SetDeadline(time.Now().Add(3 * time.Second))
		io.WriteString(local, line)
		if l, err := bufio.NewReader(local).ReadString('\n'); err != io.EOF || l != "" {
			t.Errorf("%q answered %q %v", line, l, err)
		}
		owner.mu.Lock()
		if owner.active != nil {
			t.Errorf("%q took the line as a call", line)
		}
		owner.mu.Unlock()
	}
}
