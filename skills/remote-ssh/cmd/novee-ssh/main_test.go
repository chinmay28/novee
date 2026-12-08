package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chinmay28/novee/skills/remote-ssh/remote"
)

// bench is a tool wired to a fake ssh, a clock that can be moved and a
// notifier that keeps what it was given.
type bench struct {
	*tool
	out     bytes.Buffer
	sent    []string
	sendErr error
	clock   time.Time
	log     string // one line per run of the fake ssh
}

// The fake ssh lets "pi5" in only after the file `authorized` exists next to it.
const fakeSSH = `#!/bin/sh
dir=$(dirname "$0")
echo "$*" >> "$dir/log"
while [ "$1" != "--" ]; do shift; done
host=$2; cmd=$3
case "$host" in
  pi5)    [ -e "$dir/authorized" ] || { echo "Permission denied (publickey,password)." >&2; exit 255; }
          case "$cmd" in
            "uname -n") echo raspberrypi ;;
            "ls")       printf 'Desktop\nDocuments\n' ;;
            "cat missing") echo "nope" >&2; exit 1 ;;
            "cat big")  seq 500 ;;
            "true")     ;;
            "python3 - "*) echo "remote: $cmd"; echo "script: $(cat)" ;;
            *)          echo "ran: $cmd" ;;
          esac ;;
  bare)   case "$cmd" in "python3 - "*) echo "sh: 1: python3: not found" >&2; exit 127 ;; esac ;;
  ghost*) echo "ssh: Could not resolve hostname $host: Name or service not known" >&2; exit 255 ;;
  down)   echo "ssh: connect to host down port 22: Connection refused" >&2; exit 255 ;;
  moved)  echo "Host key verification failed." >&2; exit 255 ;;
  slow)   exec sleep 30 ;;
esac
`

func newBench(t *testing.T) *bench {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "ssh")
	if err := os.WriteFile(bin, []byte(fakeSSH), 0o755); err != nil {
		t.Fatal(err)
	}
	b := &bench{clock: time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC), log: filepath.Join(dir, "log")}
	b.tool = &tool{
		out:       &b.out,
		dir:       filepath.Join(dir, "state"),
		keyPath:   filepath.Join(dir, "keys", "novee"),
		runner:    remote.Runner{SSH: bin, Key: filepath.Join(dir, "keys", "novee")},
		notify:    func(text string) error { b.sent = append(b.sent, text); return b.sendErr },
		now:       func() time.Time { return b.clock },
		localUser: "novee",
		sysadmin:  filepath.Join(dir, "sysadmin.py"),
	}
	if err := os.WriteFile(b.tool.sysadmin, []byte("print('the report')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *bench) do(args ...string) (int, string) {
	b.out.Reset()
	code := b.tool.run(args)
	return code, b.out.String()
}

func (b *bench) authorize(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(filepath.Dir(b.log), "authorized"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

func (b *bench) sshRuns() int {
	data, _ := os.ReadFile(b.log)
	return strings.Count(string(data), "\n")
}

func has(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("output lacks %q:\n%s", w, got)
		}
	}
}

// The whole story of the request this tool was written for: log in to pi5 as
// chinmay and run ls, on a machine that has never seen Novee's key.
func TestFirstLoginOffersTheKeyThenWorks(t *testing.T) {
	b := newBench(t)

	code, out := b.do("run", "chinmay@pi5", "ls")
	if code != exitError {
		t.Errorf("exit code %d, want %d", code, exitError)
	}
	has(t, out, "KEY CREATED", "Verdict: NO KEY LOGIN. pi5 answered", "as chinmay", "KEY SENT", "Then stop.")
	pub, err := os.ReadFile(b.keyPath + ".pub")
	if err != nil {
		t.Fatalf("no key pair was made: %v", err)
	}
	line := strings.TrimSpace(string(pub))
	if len(b.sent) != 1 {
		t.Fatalf("%d messages sent, want 1", len(b.sent))
	}
	has(t, b.sent[0], line, "authorized_keys", "on pi5 as chinmay", "SHA256:")
	if strings.Contains(out, line) {
		t.Error("the key went to the model as well as to the owner; it should only have to say it was sent")
	}
	priv, _ := os.ReadFile(b.keyPath)
	if strings.Contains(out+b.sent[0], strings.Split(string(priv), "\n")[1]) {
		t.Error("the private key leaked")
	}

	// Asked again before the owner added it: no second message.
	b.clock = b.clock.Add(3 * time.Minute)
	_, out = b.do("run", "chinmay@pi5", "ls")
	has(t, out, "NO KEY LOGIN", "ALREADY SENT", "3 minutes ago")
	if len(b.sent) != 1 {
		t.Errorf("%d messages sent, want still 1", len(b.sent))
	}
	// Much later it is sent again.
	b.clock = b.clock.Add(time.Hour)
	_, out = b.do("run", "chinmay@pi5", "ls")
	has(t, out, "KEY SENT")
	if len(b.sent) != 2 {
		t.Errorf("%d messages sent, want 2", len(b.sent))
	}

	// The owner adds the key; the same command now runs, with the same key.
	b.authorize(t)
	code, out = b.do("run", "chinmay@pi5", "ls")
	if code != exitOK {
		t.Errorf("exit code %d, want 0:\n%s", code, out)
	}
	has(t, out, "Verdict: OK. Ran `ls` on pi5 as chinmay, exit code 0.", "Output:\nDesktop\nDocuments\n")
	if strings.Contains(out, "KEY CREATED") {
		t.Error("a second key was made")
	}
	if again, _ := os.ReadFile(b.keyPath + ".pub"); string(again) != string(pub) {
		t.Error("the key changed between runs")
	}

	_, out = b.do("hosts")
	has(t, out, "1 machine(s) tried, login worked on 1", "- chinmay@pi5: login works")
}

func TestKeyCannotBeSent(t *testing.T) {
	b := newBench(t)
	b.sendErr = errors.New("no owner in the OpenClaw config")
	_, out := b.do("run", "chinmay@pi5", "ls")
	pub, _ := os.ReadFile(b.keyPath + ".pub")
	has(t, out, "THE KEY COULD NOT BE SENT (no owner in the OpenClaw config)", strings.TrimSpace(string(pub)), "authorized_keys")
	// Nothing is remembered as sent, so the next try sends.
	b.sendErr = nil
	_, out = b.do("run", "chinmay@pi5", "ls")
	has(t, out, "KEY SENT")
}

func TestApproval(t *testing.T) {
	b := newBench(t)
	b.authorize(t)

	code, out := b.do("run", "chinmay@pi5", "sudo reboot")
	if code != exitApproval || b.sshRuns() != 0 {
		t.Errorf("exit code %d with %d ssh runs, want %d and 0", code, b.sshRuns(), exitApproval)
	}
	has(t, out, "APPROVAL NEEDED: `sudo` is not on the list", "Nothing was run on pi5", "novee-ssh run --approve chinmay@pi5 'sudo reboot'")
	if _, err := os.Stat(b.keyPath); err == nil {
		t.Error("a refused command still made a key")
	}

	// --approve where the tool wants it, and where a model tends to put it.
	for _, args := range [][]string{
		{"run", "--approve", "chinmay@pi5", "sudo reboot"},
		{"run", "chinmay@pi5", "sudo", "reboot", "--approve"},
		{"run", "chinmay@pi5", "sudo", "reboot", "--yes", "--approve"},
		{"--approve", "chinmay@pi5", "sudo", "reboot"},
	} {
		code, out := b.do(args...)
		if code != exitOK {
			t.Errorf("%v: exit code %d\n%s", args, code, out)
		}
		has(t, out, "Verdict: OK. Ran `sudo reboot` on pi5", "ran: sudo reboot")
	}

	// A --yes inside a quoted command belongs to that command and approves nothing.
	if code, _ := b.do("run", "chinmay@pi5", "apt upgrade --yes"); code != exitApproval {
		t.Errorf("a --yes inside the command was taken as approval (exit code %d)", code)
	}
}

func TestRunForms(t *testing.T) {
	b := newBench(t)
	b.authorize(t)
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"run", "chinmay@pi5", "ls", "-la", "/tmp"}, "Ran `ls -la /tmp` on pi5 as chinmay"},
		{[]string{"run", "chinmay@pi5", "--", "ls", "-la"}, "Ran `ls -la` on pi5 as chinmay"},
		{[]string{"run", "chinmay@pi5", "df -h | grep sda"}, "ran: df -h | grep sda"},
		{[]string{"run", "chinmay@pi5", "cat", "my notes.txt"}, "ran: cat 'my notes.txt'"},
		{[]string{"run", "--user", "chinmay", "pi5", "ls", "-la"}, "Ran `ls -la` on pi5 as chinmay"},
		{[]string{"run", "--user=pi", "--timeout=5", "pi5", "ls", "-la"}, "on pi5 as pi"},
		{[]string{"run", "pi5", "ls", "-la"}, "on pi5 as novee"},
		{[]string{"exec", "chinmay@pi5:2222", "ls", "-la"}, "Ran `ls -la` on pi5 as chinmay"},
		{[]string{"chinmay@pi5", "ls", "-la"}, "Ran `ls -la` on pi5 as chinmay"},
		{[]string{"run", "chinmay@pi5", "true"}, "Output: none."},
	}
	for _, c := range cases {
		code, out := b.do(c.args...)
		if code != exitOK || !strings.Contains(out, c.want) {
			t.Errorf("%v: exit code %d, want %q in:\n%s", c.args, code, c.want, out)
		}
	}
	data, _ := os.ReadFile(b.log)
	has(t, string(data), "-p 2222 -l chinmay -- pi5 ls -la")
}

func TestBadCommandLines(t *testing.T) {
	b := newBench(t)
	for _, args := range [][]string{
		{"run"},
		{"run", "chinmay@pi5"},
		{"run", "--timeout", "0", "pi5", "ls"},
		{"run", "--timeout", "9999", "pi5", "ls"},
		{"run", "--timeout"},
		{"run", "--port", "22", "pi5", "ls"},
		{"run", "-oProxyCommand=id", "ls"},
		{"run", "chin may@pi5", "ls"},
		{"run", "pi5;id", "ls"},
		{"key", "pi5"},
		{"frobnicate;"},
	} {
		code, out := b.do(args...)
		if code != exitError || !strings.HasPrefix(out, "ERROR: ") {
			t.Errorf("%v: exit code %d, output %q; want an ERROR", args, code, out)
		}
	}
	if b.sshRuns() != 0 {
		t.Errorf("ssh ran %d times for bad command lines", b.sshRuns())
	}
}

func TestFailures(t *testing.T) {
	b := newBench(t)
	b.authorize(t)

	code, out := b.do("run", "chinmay@pi5", "cat missing")
	if code != exitError {
		t.Errorf("exit code %d for a failed command", code)
	}
	has(t, out, "Verdict: THE COMMAND FAILED", "exit code 1", "The login itself worked", "Errors:\nnope")

	_, out = b.do("run", "chinmay@ghost", "ls")
	has(t, out, "Verdict: UNKNOWN HOST", `"ghost" (ghost.local was tried too)`, "sysadmin.py scan")

	_, out = b.do("run", "chinmay@down", "ls")
	has(t, out, "Verdict: NO ANSWER. down did not accept an SSH connection", "Connection refused", "do not retry unchanged")

	_, out = b.do("run", "chinmay@moved", "ls")
	has(t, out, "Verdict: HOST KEY CHANGED", "ssh-keygen -R moved", "Stop and tell Chinmay")

	_, out = b.do("run", "--timeout", "1", "chinmay@slow", "ls")
	has(t, out, "Verdict: TIMED OUT", "after 1 seconds", "--timeout SECONDS")

	if len(b.sent) != 0 {
		t.Errorf("the key was offered for a failure that is not about the key: %q", b.sent)
	}
	_, out = b.do("hosts")
	has(t, out, "5 machine(s) tried, login worked on 1", "- chinmay@down: unreachable", "- chinmay@ghost: unknown host")
}

func TestCheck(t *testing.T) {
	b := newBench(t)
	_, out := b.do("check", "chinmay@pi5")
	has(t, out, "NO KEY LOGIN", "KEY SENT")
	b.authorize(t)
	for _, args := range [][]string{{"check", "chinmay@pi5"}, {"chinmay@pi5"}} {
		code, out := b.do(args...)
		if code != exitOK {
			t.Errorf("%v: exit code %d", args, code)
		}
		has(t, out, "Verdict: LOGIN WORKS on pi5 as chinmay. The machine calls itself raspberrypi.")
	}
}

func TestKey(t *testing.T) {
	b := newBench(t)
	code, out := b.do("key")
	if code != exitOK {
		t.Fatalf("exit code %d:\n%s", code, out)
	}
	pub, _ := os.ReadFile(b.keyPath + ".pub")
	line := strings.TrimSpace(string(pub))
	has(t, out, "Verdict: KEY CREATED", line, "Fingerprint: SHA256:", "File: "+b.keyPath+".pub")
	if len(b.sent) != 0 {
		t.Error("`key` sent a message without --send")
	}

	_, out = b.do("key", "--send")
	has(t, out, "Verdict: Novee has an SSH key.", line, "KEY SENT")
	if len(b.sent) != 1 || !strings.Contains(b.sent[0], line) {
		t.Errorf("sent = %q", b.sent)
	}

	b.sendErr = errors.New("offline")
	if code, out = b.do("key", "--send"); code != exitError || !strings.Contains(out, "THE KEY COULD NOT BE SENT (offline)") {
		t.Errorf("exit code %d:\n%s", code, out)
	}
}

func TestHostsWhenEmptyAndUsage(t *testing.T) {
	b := newBench(t)
	if _, out := b.do("hosts"); !strings.Contains(out, "no machine has been tried yet") {
		t.Errorf("hosts: %s", out)
	}
	for _, args := range [][]string{nil, {"help"}, {"--help"}} {
		if code, out := b.do(args...); code != exitOK || !strings.HasPrefix(out, "novee-ssh: ") {
			t.Errorf("%v: exit code %d, %q", args, code, out)
		}
	}
}

func TestLongOutputIsClipped(t *testing.T) {
	b := newBench(t)
	b.authorize(t)
	_, out := b.do("run", "chinmay@pi5", "cat big")
	has(t, out, "\n120\n[... 340 lines left out", "...]\n461\n", "\n500\n")
	if strings.Contains(out, "\n300\n") {
		t.Error("the middle of long output was kept")
	}
	long := strings.Repeat("x", 1000)
	if got := clip(long); len(got) > clipWidth+40 || !strings.Contains(got, "600 more characters") {
		t.Errorf("a long line was not cut: %d characters", len(got))
	}
}

func TestSysadminRunsTheScriptOnTheOtherMachine(t *testing.T) {
	b := newBench(t)
	b.authorize(t)
	for _, c := range []struct {
		args []string
		want string // the command line on the far side
	}{
		{[]string{"sysadmin", "chinmay@pi5", "overview"}, "python3 - 'overview'"},
		{[]string{"sysadmin", "chinmay@pi5"}, "python3 - 'overview'"},
		{[]string{"sysadmin", "chinmay@pi5", "services --failed"}, "python3 - 'services' '--failed'"},
		{[]string{"sysadmin", "chinmay@pi5", "sysadmin.py", "disk", "--path", "/var"}, "python3 - 'disk' '--path' '/var'"},
		{[]string{"sysadmin", "chinmay@pi5", "logs", "--grep", "it's; rm -rf /"}, `python3 - 'logs' '--grep' 'it'\''s; rm -rf /'`},
		{[]string{"sysadmin", "chinmay@pi5", "manage", "kill", "1234"}, "python3 - 'manage' 'kill' '1234'"},
		{[]string{"sysadmin", "chinmay@pi5", "manage", "kill", "1234", "--yes"}, "python3 - 'manage' 'kill' '1234'"},
		{[]string{"sysadmin", "--yes", "chinmay@pi5", "manage", "kill", "--yes", "1234"}, "python3 - 'manage' 'kill' '1234'"},
		{[]string{"sysadmin", "chinmay@pi5", "manage", "kill", "1234", "--approve"}, "python3 - 'manage' 'kill' '1234' '--yes'"},
		{[]string{"sysadmin", "--approve", "chinmay@pi5", "manage", "kill", "1234"}, "python3 - 'manage' 'kill' '1234' '--yes'"},
		{[]string{"sysadmin", "chinmay@pi5", "cpu", "--approve"}, "python3 - 'cpu'"},
		{[]string{"sysadmin", "chinmay@pi5", "cpu", "--yes"}, "python3 - 'cpu'"},
	} {
		code, out := b.do(c.args...)
		if code != exitOK || !strings.Contains(out, "Verdict: OK. Ran `sysadmin ") {
			t.Errorf("%v: code %d\n%s", c.args, code, out)
		}
		if !strings.Contains(out, "remote: "+c.want+"\n") {
			t.Errorf("%v: want %q on the far side, got\n%s", c.args, c.want, out)
		}
		if !strings.Contains(out, "script: print('the report')") {
			t.Errorf("%v: the script did not arrive as input\n%s", c.args, out)
		}
	}
}

func TestSysadminRefusals(t *testing.T) {
	b := newBench(t)
	b.authorize(t)
	if code, out := b.do("sysadmin", "chinmay@pi5", "rm", "-rf", "/"); code != exitError || !strings.Contains(out, "is not a report") {
		t.Errorf("an unknown report: code %d\n%s", code, out)
	}
	if data, _ := os.ReadFile(b.log); len(data) != 0 {
		t.Errorf("an unknown report reached ssh: %s", data)
	}
	if code, out := b.do("sysadmin", "bare", "overview"); code != exitError || !strings.Contains(out, "has no python3") || !strings.Contains(out, "novee-ssh run bare") {
		t.Errorf("no python3: code %d\n%s", code, out)
	}
	os.Remove(b.tool.sysadmin)
	if code, out := b.do("sysadmin", "chinmay@pi5", "overview"); code != exitError || !strings.Contains(out, "could not be read") {
		t.Errorf("no script: code %d\n%s", code, out)
	}
}

func TestSysadminOffersTheKeyToo(t *testing.T) {
	b := newBench(t)
	code, out := b.do("sysadmin", "chinmay@pi5", "overview")
	if code != exitError || !strings.Contains(out, "NO KEY LOGIN") || len(b.sent) != 1 {
		t.Errorf("code %d, %d messages\n%s", code, len(b.sent), out)
	}
}

// A --yes is a habit of the model's. It must neither be needed for a command
// that only looks, nor be enough for one that does more.
func TestYesIsNotApproval(t *testing.T) {
	b := newBench(t)
	b.authorize(t)
	for _, args := range [][]string{
		{"run", "chinmay@pi5", "ls", "--yes"},
		{"run", "--yes", "chinmay@pi5", "ls"},
		{"chinmay@pi5", "ls", "--yes"},
	} {
		if code, out := b.do(args...); code != exitOK || !strings.Contains(out, "Verdict: OK. Ran `ls`") {
			t.Errorf("%v: code %d\n%s", args, code, out)
		}
	}
	for _, args := range [][]string{
		{"run", "chinmay@pi5", "sudo", "reboot", "--yes"},
		{"run", "--yes", "chinmay@pi5", "sudo reboot"},
		{"run", "-y", "chinmay@pi5", "sudo reboot"},
	} {
		if code, out := b.do(args...); code != exitApproval || !strings.Contains(out, "--approve") {
			t.Errorf("%v: a --yes approved it (code %d)\n%s", args, code, out)
		}
	}
	code, out := b.do("sysadmin", "chinmay@pi5", "manage", "kill", "1234", "--yes")
	if code != exitOK || !strings.Contains(out, "only the plan") || !strings.Contains(out, "novee-ssh sysadmin --approve chinmay@pi5 manage kill 1234") {
		t.Errorf("a manage plan: code %d\n%s", code, out)
	}
}

// The exec policy is the other half: it must let every command through that
// has no --approve, and stop every one that has.
func TestExecPolicyAsksOnlyForApprove(t *testing.T) {
	data, err := os.ReadFile("../../../../config/exec-approvals.json")
	if err != nil {
		t.Skip(err)
	}
	if n := strings.Count(string(data), `"argPattern": "^(?!.*--approve).*$"`); n != 2 {
		t.Errorf("want the two novee-ssh entries to stop only at --approve, found %d", n)
	}
}
