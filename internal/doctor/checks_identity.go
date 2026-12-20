package doctor

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"time"
)

// warnBeforeExpiry is how long before NotAfter the certificate is reported.
const warnBeforeExpiry = 30 * 24 * time.Hour

// checkCertificates verifies the device certificate and key: present, a
// matching pair, and not (nearly) expired.
func checkCertificates(ctx context.Context, env *Env) result {
	res := newResult("certificates")
	certPath := filepath.Join(env.ConfigDir, "cert.pem")
	keyPath := filepath.Join(env.ConfigDir, "key.pem")
	res.detail("cert", certPath)

	_, certErr := env.stat(certPath)
	_, keyErr := env.stat(keyPath)
	certMissing := errors.Is(certErr, os.ErrNotExist)
	keyMissing := errors.Is(keyErr, os.ErrNotExist)

	switch {
	case certMissing && keyMissing:
		return res.finish(StatusWarn, "no device certificate yet; the daemon creates one on first start").
			withFix("perekat daemon")
	case certMissing || keyMissing:
		res.detail("certExists", !certMissing)
		res.detail("keyExists", !keyMissing)
		return res.finish(StatusFail, "cert.pem and key.pem are not both present").
			withFix("move cert.pem and key.pem away and restart the daemon; every paired device will have to pair again")
	case certErr != nil || keyErr != nil:
		return res.finish(StatusFail, "cannot read cert.pem or key.pem: %v / %v", certErr, keyErr)
	}

	certPEM, err := env.readFile(certPath)
	if err != nil {
		return res.finish(StatusFail, "cannot read cert.pem: %v", err)
	}
	keyPEM, err := env.readFile(keyPath)
	if err != nil {
		return res.finish(StatusFail, "cannot read key.pem: %v", err)
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return res.finish(StatusFail, "cert.pem and key.pem are not a valid pair").
			withFix("move cert.pem and key.pem away and restart the daemon; every paired device will have to pair again")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return res.finish(StatusFail, "the certificate cannot be parsed: %v", err)
	}
	sum := sha256.Sum256(leaf.Raw)
	res.detail("subject", leaf.Subject.CommonName)
	res.detail("fingerprint", hex.EncodeToString(sum[:8]))
	res.detail("notAfter", leaf.NotAfter.UTC().Format(time.RFC3339))

	now := env.now()
	switch {
	case now.After(leaf.NotAfter):
		return res.finish(StatusFail, "the device certificate expired on %s", leaf.NotAfter.Format("2006-01-02")).
			withFix("move cert.pem and key.pem away and restart the daemon; every paired device will have to pair again")
	case leaf.NotAfter.Sub(now) < warnBeforeExpiry:
		return res.finish(StatusWarn, "the device certificate expires on %s", leaf.NotAfter.Format("2006-01-02")).
			withFix("plan to re-pair the devices before the certificate expires")
	default:
		return res.finish(StatusOK, "certificate for %s is valid until %s", leaf.Subject.CommonName, leaf.NotAfter.Format("2006-01-02"))
	}
}

// permissionTarget is one file whose mode matters.
type permissionTarget struct {
	path  string
	want  os.FileMode
	label string
}

// checkPermissions verifies that secrets are not readable by others, and
// repairs the modes when they are.
func checkPermissions(ctx context.Context, env *Env) result {
	res := newResult("permissions")
	if _, err := env.stat(env.ConfigDir); errors.Is(err, os.ErrNotExist) {
		res.repair = func(ctx context.Context, env *Env) error {
			return env.mkdirAll(env.ConfigDir, 0o700)
		}
		return res.finish(StatusWarn, "the configuration directory does not exist").
			withFix("mkdir -p " + env.ConfigDir)
	}

	targets := []permissionTarget{
		{env.ConfigDir, 0o700, "config directory"},
		{filepath.Join(env.ConfigDir, "cert.pem"), 0o600, "certificate"},
		{filepath.Join(env.ConfigDir, "key.pem"), 0o600, "private key"},
		{filepath.Join(env.ConfigDir, "mcp-token"), 0o600, "MCP token"},
		{filepath.Join(env.ConfigDir, "settings.json"), 0o600, "settings"},
		{filepath.Join(env.ConfigDir, "modules.json"), 0o600, "module settings"},
		{filepath.Join(env.ConfigDir, "agent_policy.json"), 0o600, "agent policy"},
		{filepath.Join(env.ConfigDir, "agent_audit.jsonl"), 0o600, "agent audit log"},
	}
	var bad []permissionTarget
	for _, target := range targets {
		info, err := env.stat(target.path)
		if err != nil {
			continue
		}
		perm := info.Mode().Perm()
		res.detail(target.label, map[string]string{"mode": perm.String(), "want": target.want.String()})
		if tooOpen(perm, target.want) || perm&target.want != target.want {
			bad = append(bad, target)
		}
	}
	if len(bad) == 0 {
		return res.finish(StatusOK, "no secret is readable by other users")
	}
	res.repair = func(ctx context.Context, env *Env) error {
		for _, target := range bad {
			if err := env.chmod(target.path, target.want); err != nil {
				return err
			}
		}
		return nil
	}
	labels := make([]string, 0, len(bad))
	for _, target := range bad {
		labels = append(labels, target.label)
	}
	return res.finish(StatusWarn, "%d file(s) with a wrong mode: %v", len(bad), labels).
		withFix("chmod 600 <file>; chmod 700 " + env.ConfigDir)
}

// checkShares verifies the network-folder root exists and is writable.
func checkShares(ctx context.Context, env *Env) result {
	res := newResult("shares")
	root := filepath.Join(env.HomeDir, "Перекат")
	res.detail("path", root)

	info, err := env.stat(root)
	switch {
	case errors.Is(err, os.ErrNotExist):
		res.repair = func(ctx context.Context, env *Env) error {
			return env.mkdirAll(root, 0o755)
		}
		return res.finish(StatusWarn, "the network-folder root does not exist").
			withFix("mkdir -p " + root)
	case err != nil:
		return res.finish(StatusFail, "cannot read the network-folder root: %v", err)
	case !info.IsDir():
		return res.finish(StatusFail, "the network-folder root is not a directory").
			withFix("move the file away: " + root)
	}

	mode := info.Mode().Perm()
	res.detail("mode", mode.String())
	if mode&0o200 == 0 {
		res.repair = func(ctx context.Context, env *Env) error {
			return env.chmod(root, mode|0o700)
		}
		return res.finish(StatusWarn, "the network-folder root is not writable").
			withFix("chmod u+rwx " + root)
	}
	return res.finish(StatusOK, "network folders are kept in %s", root)
}
