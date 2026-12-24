package main

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

type hostKeyChange struct {
	host, keyType, fingerprint, file string
}

var (
	changedFingerprint = regexp.MustCompile(`(?m)^The fingerprint for the (ED25519|ECDSA|RSA) key sent by the remote host is\n(SHA256:[a-zA-Z0-9+/]{43})\.$`)
	changedHost        = regexp.MustCompile(`(?m)^Host key for ([^[:space:][:cntrl:]]+) has changed and you have requested strict checking\.$`)
	offendingKey       = regexp.MustCompile(`(?m)^Offending [^ ]+ key in (.+):[0-9]+$`)
)

func parseHostKeyChange(log string) (hostKeyChange, bool) {
	log = strings.ReplaceAll(log, "\r\n", "\n")
	if !strings.Contains(log, "WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!") ||
		!strings.HasSuffix(strings.TrimSpace(log), "Host key verification failed.") {
		return hostKeyChange{}, false
	}
	fp := changedFingerprint.FindStringSubmatch(log)
	host := changedHost.FindStringSubmatch(log)
	file := offendingKey.FindStringSubmatch(log)
	if fp == nil || host == nil || file == nil {
		return hostKeyChange{}, false
	}
	return hostKeyChange{host: host[1], keyType: fp[1], fingerprint: fp[2], file: file[1]}, true
}

// Check both host and file against the selected session's local SSH configuration.
// A jump host or remote shell could have printed its own diagnostics.
func (c hostKeyChange) replace(args []string) error {
	out, err := exec.Command("ssh", append([]string{"-G"}, args...)...).Output()
	if err != nil {
		return err
	}
	cfg := make(map[string]string)
	for line := range strings.SplitSeq(string(out), "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		cfg[key] = value
	}
	if cfg["proxyjump"] != "" || cfg["proxycommand"] != "" {
		return errors.New("verify the proxied SSH host manually")
	}
	address := net.JoinHostPort(cfg["hostname"], cfg["port"])
	lookup := address
	if alias := cfg["hostkeyalias"]; alias != "" {
		lookup = net.JoinHostPort(alias, "22")
	}
	if knownhosts.Normalize(lookup) != c.host {
		return errors.New("SSH host does not match the selected destination")
	}
	// ssh -G prints the files separated by spaces without quoting spaces in a
	// path. Only update the primary user file, never a system host key file.
	files := filepath.ToSlash(cfg["userknownhostsfile"])
	if strings.HasPrefix(files, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		files = filepath.ToSlash(home) + files[1:]
	}
	path := filepath.ToSlash(c.file)
	if !filepath.IsAbs(path) || !strings.HasPrefix(files+" ", path+" ") {
		return errors.New("the changed key is outside the primary UserKnownHostsFile")
	}
	key, err := c.readKey(address)
	if err != nil {
		return err
	}
	return replaceHostKey(path, lookup, key)
}

// The OpenSSH warning gives us a fingerprint, not the public key. Stop the
// handshake before authentication and only use the key the user confirmed.
func (c hostKeyChange) readKey(address string) (ssh.PublicKey, error) {
	var algorithms []string
	switch c.keyType {
	case "ED25519":
		algorithms = []string{ssh.KeyAlgoED25519}
	case "ECDSA":
		algorithms = []string{ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521}
	case "RSA":
		algorithms = []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	}
	conn, err := net.DialTimeout("tcp", address, 10*time.Second)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return nil, err
	}
	var candidate ssh.PublicKey
	stop := errors.New("host key received")
	_, _, _, err = ssh.NewClientConn(conn, address, &ssh.ClientConfig{
		HostKeyAlgorithms: algorithms,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if ssh.FingerprintSHA256(key) != c.fingerprint {
				return errors.New("SSH fingerprint changed again")
			}
			candidate = key
			return stop
		},
	})
	if !errors.Is(err, stop) {
		return nil, err
	}
	return candidate, nil
}

func replaceHostKey(path, lookup string, key ssh.PublicKey) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("expected a regular user known_hosts file")
	}
	original, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	check, err := knownhosts.New(path)
	if err != nil {
		return err
	}
	// The callback matches hashed hostnames and returns exact line numbers.
	err = check(lookup, &net.TCPAddr{}, key)
	if err == nil {
		return nil
	}
	var changed *knownhosts.KeyError
	if !errors.As(err, &changed) || len(changed.Want) == 0 {
		return err
	}
	lines := strings.SplitAfter(string(original), "\n")
	host := knownhosts.Normalize(lookup)
	replacement := host
	for _, old := range changed.Want {
		if old.Line > len(lines) {
			return fmt.Errorf("%s changed while updating SSH keys", path)
		}
		line := lines[old.Line-1]
		entry := strings.TrimLeft(line, " \t")
		i := strings.IndexAny(entry, " \t")
		if i <= 0 {
			return fmt.Errorf("invalid known_hosts entry at line %d", old.Line)
		}
		names := entry[:i]
		if strings.HasPrefix(names, "@") || strings.ContainsAny(names, "*?!") {
			return errors.New("verify marked or wildcard known_hosts entries manually")
		}
		lines[old.Line-1] = ""
		if strings.HasPrefix(names, "|1|") {
			replacement = names
			continue
		}
		hosts := strings.Split(names, ",")
		others := slices.DeleteFunc(hosts, func(name string) bool { return name == host })
		if len(others) == len(hosts) {
			return fmt.Errorf("host not found at line %d", old.Line)
		}
		if len(others) > 0 {
			lines[old.Line-1] = strings.Join(others, ",") + entry[i:]
		}
	}
	updated := strings.Join(lines, "")
	if updated != "" && !strings.HasSuffix(updated, "\n") {
		updated += "\n"
	}
	updated += knownhosts.Line([]string{replacement}, key) + "\n"
	current, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(original, current) {
		return fmt.Errorf("%s changed while updating SSH keys", path)
	}
	return writePrivateFile(path, []byte(updated))
}
