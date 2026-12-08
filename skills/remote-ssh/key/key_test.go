package key

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestEnsureCreatesOnceAndKeeps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "novee")
	pub, created, err := Ensure(path, "novee")
	if err != nil || !created {
		t.Fatalf("first Ensure: created=%v err=%v", created, err)
	}
	if !strings.HasPrefix(pub, "ssh-ed25519 ") || !strings.HasSuffix(pub, " novee") {
		t.Errorf("public key line = %q", pub)
	}
	if !strings.HasPrefix(Fingerprint(pub), "SHA256:") {
		t.Errorf("fingerprint = %q", Fingerprint(pub))
	}
	st, _ := os.Stat(path)
	if st.Mode().Perm() != 0o600 {
		t.Errorf("private key mode = %v, want 0600", st.Mode().Perm())
	}
	if st, _ := os.Stat(filepath.Dir(path)); st.Mode().Perm() != 0o700 {
		t.Errorf("folder mode = %v, want 0700", st.Mode().Perm())
	}

	// The private key is one OpenSSH reads, and it matches the public line.
	data, _ := os.ReadFile(path)
	signer, err := ssh.ParsePrivateKey(data)
	if err != nil {
		t.Fatalf("private key does not parse: %v", err)
	}
	if got := ssh.FingerprintSHA256(signer.PublicKey()); got != Fingerprint(pub) {
		t.Errorf("private and public key differ: %s vs %s", got, Fingerprint(pub))
	}

	again, created, err := Ensure(path, "other")
	if err != nil || created || again != pub {
		t.Errorf("second Ensure: %q created=%v err=%v, want the same key", again, created, err)
	}
}

func TestEnsureRestoresMissingPub(t *testing.T) {
	path := filepath.Join(t.TempDir(), "novee")
	pub, _, err := Ensure(path, "novee")
	if err != nil {
		t.Fatal(err)
	}
	for _, damage := range []func(){
		func() { os.Remove(path + ".pub") },
		func() { os.WriteFile(path+".pub", []byte("garbage\n"), 0o644) },
	} {
		damage()
		got, created, err := Ensure(path, "novee")
		if err != nil || created || got != pub {
			t.Errorf("Ensure after damage: %q created=%v err=%v", got, created, err)
		}
		if data, _ := os.ReadFile(path + ".pub"); strings.TrimSpace(string(data)) != pub {
			t.Errorf(".pub was not written again: %q", data)
		}
	}
}

func TestEnsureRefusesBrokenPrivateKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "novee")
	os.WriteFile(path, []byte("not a key"), 0o600)
	if _, created, err := Ensure(path, "novee"); err == nil || created {
		t.Errorf("Ensure on a broken key: created=%v err=%v, want an error", created, err)
	}
	if data, _ := os.ReadFile(path); string(data) != "not a key" {
		t.Error("the existing file was replaced")
	}
}

func TestFingerprintOfGarbage(t *testing.T) {
	if Fingerprint("hello") != "" {
		t.Error("garbage has a fingerprint")
	}
}
