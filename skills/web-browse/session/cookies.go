package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
)

// A browser forgets its session cookies when it closes, and some sites (a
// utility's account pages among them) keep the sign-in in nothing else. The
// keeper closes the browser after every quiet spell, so on such a site the
// owner would have to sign in again for every question. The keeper therefore
// writes the session cookies into the profile folder while the browser runs
// and puts them back when it starts it again: what a desktop browser set to
// "continue where you left off" does. The site still ends the sign-in on its
// own side whenever it chooses to.

func sessionCookieFile(profile string) string {
	return filepath.Join(ProfileDir(profile), "novee-session-cookies.json")
}

// browserCall sends one command to the browser as a whole (cookies belong to
// the browser, not to a tab) and returns its result.
func browserCall(port int, method string, params any) (json.RawMessage, error) {
	c := http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/json/version", port))
	if err != nil {
		return nil, err
	}
	var v struct {
		URL string `json:"webSocketDebuggerUrl"`
	}
	err = json.NewDecoder(resp.Body).Decode(&v)
	resp.Body.Close()
	if err != nil || v.URL == "" {
		return nil, errors.New("the browser did not say where to reach it")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, _, err := ws.Dial(ctx, v.URL)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	req, err := json.Marshal(map[string]any{"id": 1, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	if err := wsutil.WriteClientText(conn, req); err != nil {
		return nil, err
	}
	for {
		data, err := wsutil.ReadServerText(conn)
		if err != nil {
			return nil, err
		}
		var r struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &r) != nil || r.ID != 1 {
			continue // an event
		}
		if r.Error != nil {
			return nil, errors.New(r.Error.Message)
		}
		return r.Result, nil
	}
}

// saveSessionCookies writes the browser's session cookies into the profile folder.
func saveSessionCookies(profile string, port int) {
	res, err := browserCall(port, "Storage.getCookies", map[string]any{})
	if err != nil {
		return // keep what was written before
	}
	var got struct {
		Cookies []map[string]any `json:"cookies"`
	}
	if json.Unmarshal(res, &got) != nil {
		return
	}
	keep := []map[string]any{}
	for _, c := range got.Cookies {
		if s, _ := c["session"].(bool); !s {
			continue // the browser keeps these itself
		}
		k := map[string]any{}
		for _, f := range []string{"name", "value", "domain", "path", "secure", "httpOnly", "sameSite", "priority", "sourceScheme", "sourcePort", "partitionKey"} {
			if v, ok := c[f]; ok {
				k[f] = v
			}
		}
		keep = append(keep, k)
	}
	data, err := json.Marshal(keep)
	if err != nil {
		return
	}
	tmp := sessionCookieFile(profile) + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, sessionCookieFile(profile))
	}
}

// restoreSessionCookies gives a browser that has just started the session
// cookies its profile had when it last ran.
func restoreSessionCookies(profile string, port int) {
	data, err := os.ReadFile(sessionCookieFile(profile))
	if err != nil {
		return
	}
	var keep []map[string]any
	if json.Unmarshal(data, &keep) != nil || len(keep) == 0 {
		return
	}
	_, _ = browserCall(port, "Storage.setCookies", map[string]any{"cookies": keep})
}
