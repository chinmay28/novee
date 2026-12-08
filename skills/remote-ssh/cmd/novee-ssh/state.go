package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// host is what is remembered about one login (user@host[:port]).
type host struct {
	Last    time.Time `json:"last"`               // the last attempt
	Result  string    `json:"result"`             // how it ended: "ran", "denied", ...
	KeySent time.Time `json:"key_sent,omitempty"` // when the owner was last sent the key for it
}

type state struct {
	Hosts map[string]host `json:"hosts"`
}

func loadState(dir string) state {
	st := state{Hosts: map[string]host{}}
	if data, err := os.ReadFile(filepath.Join(dir, "state.json")); err == nil {
		if json.Unmarshal(data, &st) != nil || st.Hosts == nil {
			st = state{Hosts: map[string]host{}}
		}
	}
	return st
}

// save writes the state through a temporary file, so that a run that is cut
// short leaves the old state and not half of a new one.
func (st state) save(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(st, "", " ")
	tmp := filepath.Join(dir, "state.json.tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "state.json"))
}
