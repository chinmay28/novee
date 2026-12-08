package remote

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chinmay28/novee/skills/remote-ssh/target"
)

// fakeSSH writes a program that stands in for ssh. It logs its arguments, one
// run per line, and behaves by the host it is given (the word after "--").
func fakeSSH(t *testing.T) (bin, log string) {
	t.Helper()
	dir := t.TempDir()
	bin, log = filepath.Join(dir, "ssh"), filepath.Join(dir, "log")
	script := `#!/bin/sh
echo "$*" >> "` + log + `"
while [ "$1" != "--" ]; do shift; done
host=$2; cmd=$3
case "$host" in
  ok)        echo "ran: $cmd"; exit 0 ;;
  exit3)     echo out; echo oops >&2; exit 3 ;;
  denied)    echo "user@denied: Permission denied (publickey,password)." >&2; exit 255 ;;
  ghost|ghost.local) echo "ssh: Could not resolve hostname $host: Name or service not known" >&2; exit 255 ;;
  mdns)      echo "ssh: Could not resolve hostname mdns: Name or service not known" >&2; exit 255 ;;
  mdns.local) echo "ran on $host"; exit 0 ;;
  down)      echo "ssh: connect to host down port 22: Connection refused" >&2; exit 255 ;;
  changed)   echo "@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @" >&2; echo "Host key verification failed." >&2; exit 255 ;;
  odd)       echo "ssh: something new went wrong" >&2; exit 255 ;;
  own255)    exit 255 ;;
  slow)      echo started; exec sleep 30 ;;
  big)       head -c 3000000 /dev/zero | tr '\0' x; exit 0 ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, log
}

func TestRunOutcomes(t *testing.T) {
	bin, _ := fakeSSH(t)
	r := Runner{SSH: bin, Key: "/keys/novee"}
	cases := []struct {
		host    string
		outcome Outcome
		code    int
		stdout  string
		detail  string
	}{
		{"ok", Ran, 0, "ran: ls -la\n", ""},
		{"exit3", Ran, 3, "out\n", ""},
		{"own255", Ran, 255, "", ""},
		{"denied", Denied, 255, "", "user@denied: Permission denied (publickey,password)."},
		{"down", Unreachable, 255, "", "ssh: connect to host down port 22: Connection refused"},
		{"changed", HostKeyChanged, 255, "", "Host key verification failed."},
		{"odd", Failed, 255, "", "ssh: something new went wrong"},
	}
	for _, c := range cases {
		res := r.Run(context.Background(), target.Target{Host: c.host}, "ls -la")
		if res.Outcome != c.outcome || res.ExitCode != c.code || res.Stdout != c.stdout || res.Detail != c.detail {
			t.Errorf("%s: got %v code=%d stdout=%q detail=%q", c.host, res.Outcome, res.ExitCode, res.Stdout, res.Detail)
		}
	}
}

func TestRunTriesDotLocal(t *testing.T) {
	bin, log := fakeSSH(t)
	r := Runner{SSH: bin}

	res := r.Run(context.Background(), target.Target{User: "pi", Host: "mdns"}, "ls")
	if res.Outcome != Ran || res.Target.Host != "mdns.local" || res.Target.User != "pi" {
		t.Errorf("mdns: %v on %+v", res.Outcome, res.Target)
	}
	// A name that resolves neither way is reported under the name that was asked for.
	res = r.Run(context.Background(), target.Target{Host: "ghost"}, "ls")
	if res.Outcome != UnknownHost || res.Target.Host != "ghost" {
		t.Errorf("ghost: %v on %+v", res.Outcome, res.Target)
	}
	data, _ := os.ReadFile(log)
	if n := strings.Count(string(data), "\n"); n != 4 {
		t.Errorf("ssh ran %d times, want 4:\n%s", n, data)
	}
}

func TestRunTimesOut(t *testing.T) {
	bin, _ := fakeSSH(t)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	res := Runner{SSH: bin}.Run(ctx, target.Target{Host: "slow"}, "ls")
	if res.Outcome != TimedOut || res.Stdout != "started\n" {
		t.Errorf("slow: %v stdout=%q", res.Outcome, res.Stdout)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("took %v to give up", time.Since(start))
	}
}

func TestRunCapsOutput(t *testing.T) {
	bin, _ := fakeSSH(t)
	res := Runner{SSH: bin}.Run(context.Background(), target.Target{Host: "big"}, "ls")
	if res.Outcome != Ran || len(res.Stdout) != maxOutput {
		t.Errorf("big: %v with %d bytes, want %d", res.Outcome, len(res.Stdout), maxOutput)
	}
}

func TestRunWithoutSSH(t *testing.T) {
	res := Runner{SSH: filepath.Join(t.TempDir(), "missing")}.Run(context.Background(), target.Target{Host: "ok"}, "ls")
	if res.Outcome != Failed || res.Detail == "" {
		t.Errorf("missing ssh: %v %q", res.Outcome, res.Detail)
	}
}

func TestArgs(t *testing.T) {
	r := Runner{Key: "/keys/novee", ConnectTimeout: 3 * time.Second, Options: []string{"UserKnownHostsFile=/tmp/kh"}}
	got := strings.Join(r.Args(target.Target{User: "chinmay", Host: "pi5", Port: 2222}, "df -h | grep sda"), "\x00")
	want := strings.Join([]string{"-T", "-i", "/keys/novee",
		"-o", "BatchMode=yes", "-o", "IdentitiesOnly=yes", "-o", "PasswordAuthentication=no",
		"-o", "KbdInteractiveAuthentication=no", "-o", "StrictHostKeyChecking=accept-new",
		"-o", "ConnectTimeout=3", "-o", "ServerAliveInterval=15", "-o", "LogLevel=ERROR",
		"-o", "UserKnownHostsFile=/tmp/kh",
		"-p", "2222", "-l", "chinmay", "--", "pi5", "df -h | grep sda"}, "\x00")
	if got != want {
		t.Errorf("args:\n got %q\nwant %q", got, want)
	}
	// The command is one argument, whatever is in it, and comes after "--".
	args := Runner{}.Args(target.Target{Host: "pi5"}, "-oProxyCommand=id")
	if n := len(args); args[n-3] != "--" || args[n-1] != "-oProxyCommand=id" {
		t.Errorf("args = %q", args)
	}
}
