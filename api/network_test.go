package api

import "testing"

// In the network: peers, and nodes known through them, not the node alone.
func TestNetFound(t *testing.T) {
	for _, c := range []struct {
		n    Net
		want bool
	}{{Net{}, false}, {Net{Peers: 3, Nodes: 1}, false}, {Net{Nodes: 9}, false}, {Net{Peers: 1, Nodes: 2}, true}} {
		if got := c.n.Found(); got != c.want {
			t.Errorf("%+v: found %v", c.n, got)
		}
	}
	if n := Network(); n.Found() {
		t.Errorf("in the network with no node: %+v", *n)
	}
}
