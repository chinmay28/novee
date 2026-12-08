// Package remote runs one command on another machine with the system's ssh
// and says, in a fixed vocabulary, how that went.
//
// It never asks for anything: no password, no passphrase, no "are you sure".
// A login either works with the key or is reported as Denied.
package remote

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/chinmay28/novee/skills/remote-ssh/target"
)

// Outcome is how an attempt to run a command ended.
type Outcome int

const (
	// Ran: the login worked and the command ended; ExitCode is the command's own.
	Ran Outcome = iota
	// Denied: the machine answered and does not accept the key for this user.
	Denied
	// UnknownHost: the name does not resolve to an address.
	UnknownHost
	// Unreachable: there is an address, and no SSH server answered on it.
	Unreachable
	// HostKeyChanged: the machine is not the one this name was last time.
	HostKeyChanged
	// TimedOut: the command was still running when the time was up.
	TimedOut
	// Failed: ssh did not get as far as running the command, for another reason.
	Failed
)

func (o Outcome) String() string {
	return [...]string{"ran", "denied", "unknown host", "unreachable", "host key changed", "timed out", "failed"}[o]
}

// Result is what came of one Run.
type Result struct {
	Outcome  Outcome
	ExitCode int           // the remote command's exit code when Outcome is Ran
	Stdout   string        // what the command printed
	Stderr   string        // what the command, or ssh, printed as errors
	Detail   string        // ssh's own last word when Outcome is not Ran
	Target   target.Target // the login that was tried last (the host may have gained ".local")
}

// Runner holds how to reach other machines.
type Runner struct {
	SSH            string        // the ssh program; "ssh" if empty
	Key            string        // private key to offer, besides those in the user's ssh config
	ConnectTimeout time.Duration // how long to wait for a machine to answer; 8s if zero
	Options        []string      // extra "-o" values, for example "UserKnownHostsFile=/path"
}

// maxOutput bounds what is kept of each of stdout and stderr.
const maxOutput = 1 << 20

// Run logs in to t and runs command there, without a terminal and without
// input. The command is one shell command line for the far side. ctx bounds
// the whole attempt. A single-label host that does not resolve is tried once
// more as HOST.local.
func (r Runner) Run(ctx context.Context, t target.Target, command string) Result {
	return r.RunInput(ctx, t, command, nil)
}

// RunInput is Run with input: the command reads these bytes as its standard
// input, and then the end of it. That is how a script kept on this machine is
// run on the far side without being copied there.
func (r Runner) RunInput(ctx context.Context, t target.Target, command string, input []byte) Result {
	res := r.run(ctx, t, command, input)
	if res.Outcome == UnknownHost && t.Bare() && ctx.Err() == nil {
		if again := r.run(ctx, t.WithHost(t.Host+".local"), command, input); again.Outcome != UnknownHost {
			return again
		}
	}
	return res
}

// Args is the ssh command line for one attempt, without the program name.
func (r Runner) Args(t target.Target, command string) []string {
	timeout := r.ConnectTimeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	args := []string{"-T"}
	if r.Key != "" {
		args = append(args, "-i", r.Key)
	}
	for _, o := range append([]string{
		"BatchMode=yes",
		"IdentitiesOnly=yes",
		"PasswordAuthentication=no",
		"KbdInteractiveAuthentication=no",
		"StrictHostKeyChecking=accept-new",
		"ConnectTimeout=" + strconv.Itoa(int(timeout.Seconds())),
		"ServerAliveInterval=15",
		"LogLevel=ERROR",
	}, r.Options...) {
		args = append(args, "-o", o)
	}
	if t.Port != 0 {
		args = append(args, "-p", strconv.Itoa(t.Port))
	}
	if t.User != "" {
		args = append(args, "-l", t.User)
	}
	return append(args, "--", t.Host, command)
}

func (r Runner) run(ctx context.Context, t target.Target, command string, input []byte) Result {
	bin := r.SSH
	if bin == "" {
		bin = "ssh"
	}
	var stdout, stderr capped
	cmd := exec.CommandContext(ctx, bin, r.Args(t, command)...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()

	res := Result{Target: t, Stdout: stdout.String(), Stderr: stderr.String()}
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		res.Outcome = TimedOut
	case err == nil:
		res.Outcome = Ran
	case errors.As(err, &exit) && exit.ExitCode() >= 0:
		res.Outcome, res.Detail = classify(exit.ExitCode(), res.Stderr)
		res.ExitCode = exit.ExitCode()
	default:
		res.Outcome, res.Detail = Failed, err.Error()
	}
	return res
}

// classify tells ssh's own failures (always exit code 255) from the exit code
// of the remote command.
func classify(code int, stderr string) (Outcome, string) {
	if code != 255 {
		return Ran, ""
	}
	low := strings.ToLower(stderr)
	last := lastLine(stderr)
	for _, c := range []struct {
		outcome Outcome
		marks   []string
	}{
		{HostKeyChanged, []string{"remote host identification has changed", "host key verification failed"}},
		{Denied, []string{"permission denied", "too many authentication failures", "no more authentication methods"}},
		{UnknownHost, []string{"could not resolve hostname", "name or service not known"}},
		{Unreachable, []string{"connection refused", "connection timed out", "operation timed out", "no route to host",
			"network is unreachable", "connection closed by", "connection reset by"}},
	} {
		for _, m := range c.marks {
			if strings.Contains(low, m) {
				return c.outcome, last
			}
		}
	}
	if strings.TrimSpace(stderr) == "" {
		return Ran, "" // the command itself ended with 255
	}
	return Failed, last
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// capped is a buffer that keeps the first maxOutput bytes and drops the rest.
type capped struct{ buf bytes.Buffer }

func (c *capped) Write(p []byte) (int, error) {
	if room := maxOutput - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func (c *capped) String() string { return c.buf.String() }
