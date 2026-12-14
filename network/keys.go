package network

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	ygg "github.com/svanichkin/ygg"
	"github.com/yggdrasil-network/yggdrasil-go/src/address"
)

// The keys of the nodes this one had sessions with, by their addresses: a
// phone's, seen while it is online, seals the wake that calls it while it is
// not (relay.Seal: only it reads who calls). An address is its key's, so a
// key kept is checked against it. Kept in keysFile beside the node's own.
var keys struct {
	sync.Mutex
	by   map[string]ed25519.PublicKey
	file string
}

const (
	keysFile  = "ygg-keys.json"
	keysEvery = 15 * time.Second // the sessions looked at this often
	keysMost  = 1024             // kept at most (any beyond: forgotten)
)

// KeyOf is the key of the node at host, if this one ever had a session with it.
func KeyOf(host string) ed25519.PublicKey {
	keys.Lock()
	defer keys.Unlock()
	return keys.by[normal(host)]
}

// PrivateKey is the key of the node with the settings at cfgPath (made and
// kept if not there yet, as KeyAddress does).
func PrivateKey(cfgPath string) (ed25519.PrivateKey, error) {
	app, err := ygg.LoadOrInitAppConfig(cfgPath)
	if err != nil {
		return nil, err
	}
	had := app.Seed
	cfg, err := ygg.PrepareYggConfig(app)
	if err != nil {
		return nil, err
	}
	if app.Seed != had {
		if err := ygg.SaveJSON(cfgPath, app); err != nil {
			return nil, err
		}
	}
	return ed25519.PrivateKey(cfg.PrivateKey), nil
}

// AddressOf is the address of the node with key k.
func AddressOf(k ed25519.PublicKey) string {
	a := address.AddrForKey(k)
	if a == nil {
		return ""
	}
	return net.IP(a[:]).String()
}

func normal(host string) string {
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	return host
}

// loadKeys reads the keys kept beside the node's settings at cfgPath.
func loadKeys(cfgPath string) {
	keys.Lock()
	defer keys.Unlock()
	keys.by = map[string]ed25519.PublicKey{}
	if cfgPath == "" {
		return
	}
	keys.file = filepath.Join(filepath.Dir(cfgPath), keysFile)
	b, err := os.ReadFile(keys.file)
	if err != nil {
		return
	}
	var kept map[string]string
	if json.Unmarshal(b, &kept) != nil {
		return
	}
	for host, h := range kept {
		k, err := hex.DecodeString(h)
		if err == nil && len(k) == ed25519.PublicKeySize && AddressOf(k) == normal(host) {
			keys.by[normal(host)] = k
		}
	}
}

// noteKeys keeps the keys of the sessions open now; written when one is new.
func noteKeys(sessions []ed25519.PublicKey) {
	keys.Lock()
	defer keys.Unlock()
	if keys.by == nil {
		keys.by = map[string]ed25519.PublicKey{}
	}
	added := false
	for _, k := range sessions {
		host := AddressOf(k)
		if host == "" || keys.by[host] != nil {
			continue
		}
		if len(keys.by) >= keysMost {
			for h := range keys.by {
				delete(keys.by, h)
				break
			}
		}
		keys.by[host] = k
		added = true
	}
	if !added || keys.file == "" {
		return
	}
	kept := make(map[string]string, len(keys.by))
	for h, k := range keys.by {
		kept[h] = hex.EncodeToString(k)
	}
	if b, err := json.Marshal(kept); err == nil {
		_ = os.WriteFile(keys.file, b, 0o600)
	}
}

// watchKeys notes the sessions' keys at each tick until stop.
func (t *yggTransport) watchKeys(ticks <-chan time.Time, stop <-chan struct{}) {
	for {
		select {
		case <-stop:
			return
		case <-ticks:
			var ks []ed25519.PublicKey
			for _, s := range t.node.Core.GetSessions() {
				ks = append(ks, s.Key)
			}
			noteKeys(ks)
		}
	}
}
