// Package key keeps the one SSH key pair a machine's assistant logs in with.
package key

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Ensure returns the public key that belongs to the private key at path, in
// the one-line form an authorized_keys file takes. The public key is read
// from path + ".pub".
//
// When there is no private key yet, Ensure makes an ed25519 pair without a
// passphrase (private key 0600, its folder 0700), labels it with comment and
// reports created. An existing private key is never replaced; if only its
// ".pub" is missing, that file is written again from the private key.
func Ensure(path, comment string) (pub string, created bool, err error) {
	priv, err := os.ReadFile(path)
	switch {
	case err == nil:
		if data, err := os.ReadFile(path + ".pub"); err == nil {
			if line := strings.TrimSpace(string(data)); valid(line) {
				return line, false, nil
			}
		}
		signer, err := ssh.ParsePrivateKey(priv)
		if err != nil {
			return "", false, fmt.Errorf("%s is not a usable private key: %w", path, err)
		}
		pub = line(signer.PublicKey(), comment)
		return pub, false, os.WriteFile(path+".pub", []byte(pub+"\n"), 0o644)
	case !errors.Is(err, os.ErrNotExist):
		return "", false, err
	}

	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", false, err
	}
	block, err := ssh.MarshalPrivateKey(private, comment)
	if err != nil {
		return "", false, err
	}
	sshPub, err := ssh.NewPublicKey(public)
	if err != nil {
		return "", false, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", false, err
	}
	// O_EXCL: if another run made the key in the meantime, keep that one.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return Ensure(path, comment)
	}
	if err != nil {
		return "", false, err
	}
	_, err = f.Write(pem.EncodeToMemory(block))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(path)
		return "", false, err
	}
	pub = line(sshPub, comment)
	return pub, true, os.WriteFile(path+".pub", []byte(pub+"\n"), 0o644)
}

// Fingerprint is the SHA256 fingerprint of a public key line, as `ssh-keygen
// -l` prints it, or "" if the line is not a public key.
func Fingerprint(pub string) string {
	k, _, _, _, err := ssh.ParseAuthorizedKey([]byte(pub))
	if err != nil {
		return ""
	}
	return ssh.FingerprintSHA256(k)
}

func valid(pub string) bool { return Fingerprint(pub) != "" && !strings.Contains(pub, "\n") }

func line(k ssh.PublicKey, comment string) string {
	s := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))
	if comment != "" {
		s += " " + comment
	}
	return s
}
