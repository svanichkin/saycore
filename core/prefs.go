package core

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// The network's switches: the local network (Yggdrasil's discovery of
// Say nodes in it, which shows them our local address) and P2P (direct links through the NATs, which show a
// peer in a call our public address). Kept beside the configuration
// (config.json: config-net.json); -nolan and -nodirect (and -ghost) turn
// them off for that run whatever is kept.

var netPrefs struct {
	sync.Mutex
	path      string
	LAN       bool `json:"lan"`
	Direct    bool `json:"direct"`
	forcedLAN bool // off by the command line
	forcedP2P bool
	onChange  []func()
}

// PrefsPath is the file keeping them, beside the configuration cfg
// (config.json: config-net.json; "": none).
func PrefsPath(cfg string) string {
	if cfg == "" {
		return ""
	}
	return strings.TrimSuffix(cfg, filepath.Ext(cfg)) + "-net.json"
}

// LoadPrefs reads them (both on when none are kept); noLAN, noDirect:
// the command line's.
func LoadPrefs(path string, noLAN, noDirect bool) {
	netPrefs.Lock()
	defer netPrefs.Unlock()
	netPrefs.path, netPrefs.LAN, netPrefs.Direct = path, true, true
	netPrefs.forcedLAN, netPrefs.forcedP2P = noLAN, noDirect
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &netPrefs); err != nil {
			log.Printf("[net] %s: %v", path, err)
			netPrefs.LAN, netPrefs.Direct = true, true
		}
	}
}

// LAN and Direct are the switches as they take effect.
func LAN() bool {
	netPrefs.Lock()
	defer netPrefs.Unlock()
	return netPrefs.LAN && !netPrefs.forcedLAN
}

func Direct() bool {
	netPrefs.Lock()
	defer netPrefs.Unlock()
	return netPrefs.Direct && !netPrefs.forcedP2P
}

// The switches (setPref).
const (
	prefLAN = iota
	prefDirect
)

// setPref turns a switch, keeps it and applies it: the local network and
// P2P are what a call may turn on (call_links.go); a call in progress
// takes them at once.
func setPref(which int, on bool) {
	netPrefs.Lock()
	switch which {
	case prefLAN:
		netPrefs.LAN = on
	case prefDirect:
		netPrefs.Direct = on
	}
	path := netPrefs.path
	data, _ := json.Marshal(struct {
		LAN    bool `json:"lan"`
		Direct bool `json:"direct"`
	}{netPrefs.LAN, netPrefs.Direct})
	hooks := append([]func(){}, netPrefs.onChange...)
	netPrefs.Unlock()
	if path != "" {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			log.Printf("[net] the switches not kept: %v", err)
		}
	}
	for _, f := range hooks { // a call in progress takes them at once (call_links.go)
		f()
	}
}

// OnPrefs is told when a switch turns (the tray's menu, built again).
func OnPrefs(f func()) {
	netPrefs.Lock()
	netPrefs.onChange = append(netPrefs.onChange, f)
	netPrefs.Unlock()
}

// SetLAN and SetDirect turn a switch, keep it and apply it.
func SetLAN(on bool)    { setPref(prefLAN, on) }
func SetDirect(on bool) { setPref(prefDirect, on) }

// Forced reports the switches the command line turned off (-nolan,
// -nodirect): they stay off whatever is kept.
func Forced() (lan, direct bool) {
	netPrefs.Lock()
	defer netPrefs.Unlock()
	return netPrefs.forcedLAN, netPrefs.forcedP2P
}
