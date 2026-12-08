// Command novee-ssh logs in to another machine over SSH with Novee's own key
// and runs one command there. When a machine does not accept the key yet, it
// sends the owner the public key and the line that adds it.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/chinmay28/novee/skills/remote-ssh/guard"
	"github.com/chinmay28/novee/skills/remote-ssh/key"
	"github.com/chinmay28/novee/skills/remote-ssh/remote"
	"github.com/chinmay28/novee/skills/remote-ssh/target"
)

const usage = `novee-ssh: log in to another machine over SSH with Novee's own key and run a command there.

  run TARGET COMMAND         run COMMAND on TARGET and print what it printed
                             TARGET is HOST, USER@HOST or USER@HOST:PORT (a name or an IP address)
                             for example: novee-ssh run chinmay@pi5 ls -la
                                          novee-ssh run chinmay@pi5 "df -h | grep sda"
  sysadmin TARGET REPORT     a system report of TARGET by the linux-sysadmin script, run there:
                             overview, cpu, memory, disk, processes, services, logs, network,
                             docker, hardware, users, packages ... with the script's own options
                             for example: novee-ssh sysadmin chinmay@pi5 overview
                                          novee-ssh sysadmin chinmay@pi5 services --failed
  check TARGET               does the login work?
  key                        Novee's public key (a key pair is made if there is none)
  key --send                 send the public key to Chinmay in the chat
  hosts                      the machines tried so far and how the last login went

Options for run and sysadmin, before TARGET: --approve   --timeout SECONDS (default 45, for sysadmin 180; at most 600)   --user USER

A command that only looks (ls, cat, df, ps, systemctl status ...) runs at once. Any other command
stops with APPROVAL NEEDED and runs only with --approve, which asks Chinmay. A --yes changes nothing:
it is not needed for a command that only looks and not enough for one that does more.
A machine that does not accept the key yet gives NO KEY LOGIN: Chinmay is sent the public key and the
line that adds it. No password is ever asked for, read or typed.
`

const (
	exitOK       = 0
	exitError    = 1
	exitApproval = 3

	defaultTimeout  = 45 * time.Second
	sysadminTimeout = 180 * time.Second // a LAN scan or a walk through a big folder takes minutes
	maxTimeout      = 600 * time.Second
	resendAfter     = 10 * time.Minute // the owner is not sent the same key for the same login more often
	scanCommand     = "python3 /home/chinmay/.openclaw/workspace/skills/linux-sysadmin/scripts/sysadmin.py scan"
)

// tool is one run of the program with everything it touches outside itself.
type tool struct {
	out       io.Writer
	dir       string                  // where the state is kept
	keyPath   string                  // Novee's private key
	runner    remote.Runner           // how commands reach other machines
	notify    func(text string) error // a message to the owner
	now       func() time.Time
	localUser string // who ssh logs in as when no user is named
	sysadmin  string // the linux-sysadmin script that `sysadmin` runs on the far side
}

func main() {
	home, _ := os.UserHomeDir()
	t := &tool{
		out:     os.Stdout,
		dir:     filepath.Join(home, ".local", "share", "novee", "ssh"),
		keyPath: filepath.Join(home, ".ssh", "novee"),
		notify:  notifyOwner,
		now:     time.Now,
	}
	t.sysadmin = filepath.Join(home, ".openclaw", "workspace", "skills", "linux-sysadmin", "scripts", "sysadmin.py")
	if p := os.Getenv("NOVEE_SSH_SYSADMIN"); p != "" {
		t.sysadmin = p
	}
	if d := os.Getenv("NOVEE_SSH_DIR"); d != "" { // everything in one folder, for tests
		t.dir, t.keyPath = d, filepath.Join(d, "key")
	}
	if u, err := user.Current(); err == nil {
		t.localUser = u.Username
	}
	t.runner = remote.Runner{SSH: os.Getenv("NOVEE_SSH_BIN"), Key: t.keyPath}
	os.Exit(t.run(os.Args[1:]))
}

func (t *tool) run(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(t.out, usage)
		return exitOK
	}
	switch args[0] {
	case "help", "-h", "--help":
		fmt.Fprint(t.out, usage)
		return exitOK
	case "key":
		return t.cmdKey(args[1:])
	case "hosts", "status":
		return t.cmdHosts()
	case "check", "login", "test":
		return t.cmdRun(args[1:], true)
	case "run", "exec":
		return t.cmdRun(args[1:], false)
	case "sysadmin", "admin", "sys", "report":
		return t.cmdSysadmin(args[1:])
	}
	// "novee-ssh chinmay@pi5 ls" is what a model writes that knows ssh.
	if _, err := target.Parse(args[0]); err == nil || strings.HasPrefix(args[0], "-") {
		return t.cmdRun(args, len(args) == 1)
	}
	return t.fail("unknown command %q. Run `novee-ssh help`.", args[0])
}

func (t *tool) fail(format string, a ...any) int {
	fmt.Fprintf(t.out, "ERROR: "+format+"\n", a...)
	return exitError
}

// request is a parsed `run` or `check` command line.
type request struct {
	target  target.Target
	command string   // the command as it is shown, and as it is run unless remote is set
	words   []string // the command as the words it was given in
	remote  string   // the command line for the far side, when it is not command itself
	input   []byte   // what the command reads as its input
	yes     bool
	timeout time.Duration
	timed   bool // --timeout was given
}

// parseRun reads [--approve] [--timeout N] [--user U] TARGET [--] COMMAND...
// Options are read only before TARGET; after it everything belongs to the
// command, except a final --approve or --yes, which a model tends to put last.
// --approve is the owner's approval (the exec policy asks him when it sees
// it). --yes is read and dropped: a model adds it out of habit to commands
// that only look, and those must not cost the owner an approval.
func parseRun(args []string) (request, error) {
	req := request{timeout: defaultTimeout}
	userName := ""
	i := 0
	for ; i < len(args) && strings.HasPrefix(args[i], "-"); i++ {
		name, value, hasValue := strings.Cut(args[i], "=")
		next := func() (string, error) {
			if hasValue {
				return value, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s needs a value", name)
			}
			i++
			return args[i], nil
		}
		switch name {
		case "--approve", "--approved":
			req.yes = true
		case "--yes", "-y":
		case "--timeout":
			v, err := next()
			if err != nil {
				return req, err
			}
			n, err := strconv.Atoi(strings.TrimSuffix(v, "s"))
			if err != nil || n < 1 || time.Duration(n)*time.Second > maxTimeout {
				return req, fmt.Errorf("--timeout takes seconds, 1 to %d", int(maxTimeout.Seconds()))
			}
			req.timeout, req.timed = time.Duration(n)*time.Second, true
		case "--user", "-l":
			v, err := next()
			if err != nil {
				return req, err
			}
			userName = v
		default:
			return req, fmt.Errorf("unknown option %s (options go before the machine: --approve, --timeout SECONDS, --user USER)", name)
		}
	}
	if i >= len(args) {
		return req, fmt.Errorf("no machine named. Usage: novee-ssh run USER@HOST COMMAND")
	}
	spec := args[i]
	if userName != "" && !strings.Contains(spec, "@") {
		spec = userName + "@" + spec
	}
	var err error
	if req.target, err = target.Parse(spec); err != nil {
		return req, fmt.Errorf("%v. A machine is HOST, USER@HOST or USER@HOST:PORT", err)
	}
	words := args[i+1:]
	if len(words) > 0 && words[0] == "--" {
		words = words[1:]
	}
	for n := len(words); n > 1 && (words[n-1] == "--yes" || words[n-1] == "--approve"); n = len(words) {
		req.yes = req.yes || words[n-1] == "--approve"
		words = words[:n-1]
	}
	req.words, req.command = words, joinWords(words)
	return req, nil
}

// joinWords makes one command line of the words the shell handed over. A
// single word is taken as written: it is the whole command, quoted by the
// caller. Among several, a word with a space in it was quoted and stays one word.
func joinWords(words []string) string {
	if len(words) == 1 {
		return strings.TrimSpace(words[0])
	}
	quoted := make([]string, len(words))
	for i, w := range words {
		if w == "" || strings.ContainsAny(w, " \t\n") {
			w = shellQuote(w)
		}
		quoted[i] = w
	}
	return strings.Join(quoted, " ")
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func (t *tool) cmdRun(args []string, check bool) int {
	req, err := parseRun(args)
	if err != nil {
		return t.fail("%v", err)
	}
	if check {
		req.command = "uname -n"
	}
	if req.command == "" {
		return t.fail("no command given. Usage: novee-ssh run %s COMMAND (or: novee-ssh check %s)", req.target, req.target)
	}
	if ok, why := guard.ReadOnly(req.command); !ok && !req.yes {
		fmt.Fprintf(t.out, "APPROVAL NEEDED: %s.\nNothing was run on %s.\n", why, req.target.Host)
		fmt.Fprintf(t.out, "If Chinmay asked for exactly this command on this machine, run once: novee-ssh run --approve %s %s\n", req.target, shellQuote(req.command))
		fmt.Fprintln(t.out, "Otherwise tell him the exact command and the machine and ask first. --approve makes OpenClaw ask him to approve it; --yes does nothing.")
		return exitApproval
	}
	return t.execute(req, check)
}

// sysadminReports are the commands of the linux-sysadmin script.
var sysadminReports = map[string]bool{
	"overview": true, "cpu": true, "memory": true, "disk": true, "processes": true, "top": true, "ps": true,
	"services": true, "logs": true, "network": true, "net": true, "scan": true, "wifi": true, "docker": true,
	"hardware": true, "hw": true, "users": true, "packages": true, "pkg": true, "ping": true, "trace": true,
	"dns": true, "portcheck": true, "manage": true,
}

// cmdSysadmin runs the linux-sysadmin script on another machine. The script
// stays here: python3 over there reads it from its input, so nothing is
// installed or left on that machine. The script only reads, except
// `manage ... --yes`. The script gets that flag only when this program was
// given --approve, which is what the exec policy asks the owner about.
func (t *tool) cmdSysadmin(args []string) int {
	req, err := parseRun(args)
	if err != nil {
		return t.fail("%v", strings.ReplaceAll(err.Error(), "novee-ssh run USER@HOST COMMAND", "novee-ssh sysadmin USER@HOST REPORT"))
	}
	words := req.words
	if len(words) == 1 {
		words = strings.Fields(words[0]) // "services --failed" given as one quoted word
	}
	for len(words) > 0 && (strings.HasSuffix(words[0], "sysadmin.py") || words[0] == "python3" || words[0] == "sysadmin") {
		words = words[1:] // the script's own name, written out of habit
	}
	if len(words) == 0 {
		words = []string{"overview"}
	}
	if !sysadminReports[words[0]] {
		return t.fail("%q is not a report of the sysadmin script. Reports: overview, cpu, memory, disk, processes, services, logs, network, scan, wifi, docker, hardware, users, packages, ping, trace, dns, portcheck, manage. For any other command: novee-ssh run %s COMMAND", words[0], req.target)
	}
	kept := words[:0:0]
	for _, w := range words {
		if w != "--yes" && w != "--approve" {
			kept = append(kept, w)
		}
		req.yes = req.yes || w == "--approve"
	}
	words = kept
	plan := words[0] == "manage" && !req.yes
	if words[0] == "manage" && req.yes {
		words = append(words, "--yes")
	}
	script, err := os.ReadFile(t.sysadmin)
	if err != nil {
		return t.fail("the linux-sysadmin script could not be read (%v). Use plain commands instead: novee-ssh run %s COMMAND", err, req.target)
	}
	quoted := make([]string, len(words))
	for i, w := range words {
		quoted[i] = shellQuote(w)
	}
	req.command = "sysadmin " + strings.Join(words, " ")
	req.remote = "python3 - " + strings.Join(quoted, " ")
	req.input = script
	if !req.timed {
		req.timeout = sysadminTimeout
	}
	code := t.execute(req, false)
	if plan && code == exitOK {
		fmt.Fprintf(t.out, "This was only the plan; nothing was changed on %s. On another machine the flag that carries it out is --approve, not --yes: novee-ssh sysadmin --approve %s %s\n", req.target.Host, req.target, strings.Join(words, " "))
		fmt.Fprintln(t.out, "Run that once, and only if Chinmay asked for exactly this or agreed to the plan. OpenClaw then asks him to approve it.")
	}
	return code
}

// execute logs in, runs what req says, remembers how the login went and reports.
func (t *tool) execute(req request, check bool) int {
	pub, created, err := key.Ensure(t.keyPath, "novee")
	if err != nil {
		return t.fail("Novee's SSH key could not be read or made: %v", err)
	}
	if created {
		fmt.Fprintf(t.out, "KEY CREATED: Novee had no SSH key; a new pair is in %s.\n", t.keyPath)
	}

	ctx, cancel := context.WithTimeout(context.Background(), req.timeout)
	defer cancel()
	command := req.command
	if req.remote != "" {
		command = req.remote
	}
	res := t.runner.RunInput(ctx, req.target, command, req.input)

	st := loadState(t.dir)
	name := req.target.String()
	h := st.Hosts[name]
	h.Last, h.Result = t.now(), res.Outcome.String()
	code := t.report(req, res, check, pub, &h)
	st.Hosts[name] = h
	if err := st.save(t.dir); err != nil {
		fmt.Fprintf(t.out, "(the list of machines could not be saved: %v)\n", err)
	}
	return code
}

// report prints how a run ended and what to do next, and returns the exit code.
func (t *tool) report(req request, res remote.Result, check bool, pub string, h *host) int {
	machine := res.Target.Host
	who := res.Target.User
	if who == "" {
		who = t.localUser
	}
	as := ""
	if who != "" {
		as = " as " + who
	}
	switch res.Outcome {
	case remote.Ran:
		if check && res.ExitCode == 0 {
			fmt.Fprintf(t.out, "Verdict: LOGIN WORKS on %s%s. The machine calls itself %s.\n", machine, as, strings.TrimSpace(res.Stdout))
			return exitOK
		}
		if res.ExitCode == 0 {
			fmt.Fprintf(t.out, "Verdict: OK. Ran `%s` on %s%s, exit code 0.\n", req.command, machine, as)
		} else {
			fmt.Fprintf(t.out, "Verdict: THE COMMAND FAILED. `%s` on %s%s ended with exit code %d. The login itself worked.\n", req.command, machine, as, res.ExitCode)
		}
		t.printOutput(res)
		if req.input != nil && res.ExitCode == 127 {
			fmt.Fprintf(t.out, "%s has no python3, so the sysadmin reports cannot run there. Use plain commands instead: novee-ssh run %s \"df -h\" (or free -h, uptime, ps aux, systemctl status ...).\n", machine, req.target)
		}
		if res.ExitCode != 0 {
			return exitError
		}
		return exitOK

	case remote.Denied:
		fmt.Fprintf(t.out, "Verdict: NO KEY LOGIN. %s answered but does not accept Novee's key%s yet. Nothing was run.\n", machine, as)
		return t.offerKey(req, machine, who, pub, h)

	case remote.UnknownHost:
		tried := ""
		if req.target.Bare() {
			tried = fmt.Sprintf(" (%s.local was tried too)", req.target.Host)
		}
		fmt.Fprintf(t.out, "Verdict: UNKNOWN HOST. No machine answers to the name %q%s. Nothing was run.\n", req.target.Host, tried)
		fmt.Fprintf(t.out, "Next: find its address with the LAN scan: %s\n", scanCommand)
		fmt.Fprintln(t.out, "Then run the same novee-ssh command with the IP address in place of the name. If the scan does not show which device it is, ask Chinmay for the address.")

	case remote.Unreachable:
		fmt.Fprintf(t.out, "Verdict: NO ANSWER. %s did not accept an SSH connection: %s\n", machine, res.Detail)
		fmt.Fprintln(t.out, "The machine is off, not on the network, or has no SSH server running (or uses another port: USER@HOST:PORT). Nothing was run. Tell Chinmay; do not retry unchanged.")

	case remote.HostKeyChanged:
		fmt.Fprintf(t.out, "Verdict: HOST KEY CHANGED. %s is not the machine that had this name or address last time. Nothing was run.\n", machine)
		fmt.Fprintf(t.out, "Stop and tell Chinmay. If he reinstalled that machine, he clears the old entry himself on this VM: ssh-keygen -R %s\n", machine)

	case remote.TimedOut:
		fmt.Fprintf(t.out, "Verdict: TIMED OUT. `%s` on %s was still running after %d seconds and was stopped here; it may still be running there.\n", req.command, machine, int(req.timeout.Seconds()))
		fmt.Fprintf(t.out, "For a command that takes long, add --timeout SECONDS (at most %d) before the machine. A command that waits for input or never ends cannot be run this way.\n", int(maxTimeout.Seconds()))
		t.printOutput(res)

	default:
		return t.fail("ssh could not run the command on %s: %s", machine, res.Detail)
	}
	return exitError
}

// offerKey sends the owner the public key and the line that adds it on the
// machine, at most once per resendAfter for the same login.
func (t *tool) offerKey(req request, machine, who, pub string, h *host) int {
	if !h.KeySent.IsZero() && t.now().Sub(h.KeySent) < resendAfter {
		fmt.Fprintf(t.out, "ALREADY SENT: Chinmay got Novee's public key for %s %d minutes ago and it is not added yet.\n", machine, int(t.now().Sub(h.KeySent).Minutes()))
		fmt.Fprintf(t.out, "Reply: \"%s still does not accept my key. The message I sent earlier has the key and the line to run there%s. Tell me when it is done.\" Then stop.\n", machine, asUser(who))
		return exitError
	}
	if err := t.notify(keyMessage(machine, who, pub)); err != nil {
		fmt.Fprintf(t.out, "THE KEY COULD NOT BE SENT (%v). Give Chinmay these two lines exactly as they are:\n", err)
		fmt.Fprintf(t.out, "Run this once on %s%s:\n%s\n", machine, asUser(who), addLine(pub))
		fmt.Fprintln(t.out, "Then stop and wait until he says it is done.")
		return exitError
	}
	h.KeySent = t.now()
	fmt.Fprintf(t.out, "KEY SENT: Chinmay got a message with Novee's public key and the one line that adds it on %s.\n", machine)
	fmt.Fprintf(t.out, "Reply: \"%s does not accept my SSH key yet. I sent you my public key and the line to run on %s%s. Tell me when it is done and I will run it again.\"\n", machine, machine, asUser(who))
	fmt.Fprintln(t.out, "Then stop. Do not try another user, a password or another tool. When he says it is done, run the same novee-ssh command again.")
	return exitError
}

func asUser(who string) string {
	if who == "" {
		return ""
	}
	return " as " + who
}

// addLine is the shell line that lets pub log in to the account it is run in.
func addLine(pub string) string {
	return "mkdir -p ~/.ssh && chmod 700 ~/.ssh && echo '" + pub + "' >> ~/.ssh/authorized_keys && chmod 600 ~/.ssh/authorized_keys"
}

func keyMessage(machine, who, pub string) string {
	return fmt.Sprintf("%s does not accept my SSH key yet, so I could not log in%s. To let me in, run this once on %s%s:\n\n%s\n\nThat adds my public key (fingerprint %s) to the account's authorized_keys. Tell me when it is done and I will try again.",
		machine, asUser(who), machine, asUser(who), addLine(pub), key.Fingerprint(pub))
}

func (t *tool) printOutput(res remote.Result) {
	out, errs := strings.TrimRight(res.Stdout, "\n"), strings.TrimRight(res.Stderr, "\n")
	if out == "" && errs == "" {
		fmt.Fprintln(t.out, "Output: none. The command printed nothing.")
		return
	}
	if out != "" {
		fmt.Fprintf(t.out, "Output:\n%s\n", clip(out))
	}
	if errs != "" {
		fmt.Fprintf(t.out, "Errors:\n%s\n", clip(errs))
	}
}

const (
	clipHead  = 120 // lines kept from the start of long output
	clipTail  = 40  // and from its end
	clipWidth = 400 // characters kept of a long line
)

// clip keeps output short enough for a small model: the start and the end of
// many lines, and the start of a very long line.
func clip(s string) string {
	lines := strings.Split(s, "\n")
	if len(lines) > clipHead+clipTail {
		left := len(lines) - clipHead - clipTail
		kept := append([]string{}, lines[:clipHead]...)
		kept = append(kept, fmt.Sprintf("[... %d lines left out; narrow the command with grep, head or tail to see them ...]", left))
		lines = append(kept, lines[len(lines)-clipTail:]...)
	}
	for i, l := range lines {
		if r := []rune(l); len(r) > clipWidth {
			lines[i] = string(r[:clipWidth]) + fmt.Sprintf(" [... %d more characters]", len(r)-clipWidth)
		}
	}
	return strings.Join(lines, "\n")
}

func (t *tool) cmdKey(args []string) int {
	send := false
	for _, a := range args {
		if a != "--send" && a != "send" {
			return t.fail("unknown argument %q. Usage: novee-ssh key [--send]", a)
		}
		send = true
	}
	pub, created, err := key.Ensure(t.keyPath, "novee")
	if err != nil {
		return t.fail("Novee's SSH key could not be read or made: %v", err)
	}
	if created {
		fmt.Fprintln(t.out, "Verdict: KEY CREATED. Novee had no SSH key; a new pair was made.")
	} else {
		fmt.Fprintln(t.out, "Verdict: Novee has an SSH key.")
	}
	fmt.Fprintf(t.out, "Public key (safe to share; one line, copy it exactly):\n%s\n", pub)
	fmt.Fprintf(t.out, "Fingerprint: %s\nFile: %s.pub\n", key.Fingerprint(pub), t.keyPath)
	fmt.Fprintln(t.out, "A machine lets Novee in once that line is in ~/.ssh/authorized_keys of the user there. The private key never leaves this VM; never print or send it.")
	if send {
		msg := fmt.Sprintf("My SSH public key:\n\n%s\n\nTo let me log in to a machine, run this once there, as the user I should log in as:\n\n%s", pub, addLine(pub))
		if err := t.notify(msg); err != nil {
			fmt.Fprintf(t.out, "THE KEY COULD NOT BE SENT (%v). Give Chinmay the public key line above exactly as it is.\n", err)
			return exitError
		}
		fmt.Fprintln(t.out, "KEY SENT: Chinmay got the public key and the line that adds it, as a message. Say so; do not repeat the key.")
	}
	return exitOK
}

func (t *tool) cmdHosts() int {
	st := loadState(t.dir)
	if len(st.Hosts) == 0 {
		fmt.Fprintln(t.out, "Verdict: no machine has been tried yet. Try one: novee-ssh check USER@HOST")
		return exitOK
	}
	names := make([]string, 0, len(st.Hosts))
	works := 0
	for n, h := range st.Hosts {
		names = append(names, n)
		if h.Result == remote.Ran.String() {
			works++
		}
	}
	sort.Strings(names)
	fmt.Fprintf(t.out, "Verdict: %d machine(s) tried, login worked on %d the last time.\n", len(names), works)
	for _, n := range names {
		h := st.Hosts[n]
		what := map[string]string{
			remote.Ran.String():    "login works",
			remote.Denied.String(): "key not accepted yet",
		}[h.Result]
		if what == "" {
			what = h.Result
		}
		fmt.Fprintf(t.out, "- %s: %s (last tried %s)\n", n, what, h.Last.Local().Format("Jan 2 15:04"))
	}
	return exitOK
}
