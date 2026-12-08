// Package target reads the name of a machine to log in to: [user@]host[:port].
//
// A target ends up on an ssh command line, so Parse accepts only what a user
// name, a host name or an IPv4 address can contain. Nothing that Parse returns
// can be taken for an ssh option.
package target

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Target is one login: a machine, and optionally the user and the port.
// An empty User and a zero Port mean "whatever ssh would use".
type Target struct {
	User string
	Host string
	Port int
}

var (
	userRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,31}$`)
	hostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]{0,251}[A-Za-z0-9])?$`)
)

// Parse reads "host", "user@host", "host:22" or "user@host:22".
// A leading "ssh://" is accepted and dropped.
func Parse(s string) (Target, error) {
	var t Target
	s = strings.TrimPrefix(strings.TrimSpace(s), "ssh://")
	if s == "" {
		return t, errors.New("no machine named")
	}
	host := s
	if i := strings.LastIndex(s, "@"); i >= 0 {
		t.User, host = s[:i], s[i+1:]
		if !userRe.MatchString(t.User) {
			return Target{}, fmt.Errorf("%q is not a user name", t.User)
		}
	}
	if i := strings.LastIndex(host, ":"); i >= 0 {
		p, err := strconv.Atoi(host[i+1:])
		if err != nil || p < 1 || p > 65535 {
			return Target{}, fmt.Errorf("%q is not a port", host[i+1:])
		}
		t.Port, host = p, host[:i]
	}
	if !hostRe.MatchString(host) || strings.Contains(host, "..") {
		return Target{}, fmt.Errorf("%q is not a host name or an address", host)
	}
	t.Host = host
	return t, nil
}

// String is the target as Parse reads it.
func (t Target) String() string {
	s := t.Host
	if t.User != "" {
		s = t.User + "@" + s
	}
	if t.Port != 0 {
		s += ":" + strconv.Itoa(t.Port)
	}
	return s
}

// WithHost is the same login on another name for the machine.
func (t Target) WithHost(host string) Target {
	t.Host = host
	return t
}

// Bare reports whether the host is a single label: no dots, so not an
// address and not a full name. Such a name may also answer as NAME.local.
func (t Target) Bare() bool { return !strings.Contains(t.Host, ".") }
