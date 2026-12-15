// Tool sign-manifest manages SleekLocal's dual minisign Ed25519 signing keys:
//   - Default mode: loads/creates keys in .local/keys/ (NEVER tracked by Git),
//     writes internal/runtimes/keys.go, and signs runtimes.json -> runtimes.json.minisig.
//   - `-sign-file <path>`: signs any release artifact (e.g. SHA256SUMS.txt) without
//     touching internal/runtimes/keys.go, and verifies against embedded TrustedPublicKeys.
//   - `-verify-file <path>`: verifies a file against its .minisig using embedded TrustedPublicKeys.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/SleekEngine/sleeklocal-press/internal/runtimes"
)

func main() {
	var (
		keysDir      string
		manifestPath string
		sigPath      string
		keysGoPath   string
		signFile     string
		verifyFile   string
		keyFile      string
		useSpare     bool
	)
	flag.StringVar(&keysDir, "keys-dir", filepath.Join(".local", "keys"), "Directory for private keys (must be gitignored)")
	flag.StringVar(&manifestPath, "manifest", "runtimes.json", "Path to runtimes.json")
	flag.StringVar(&sigPath, "sig", "", "Output/input signature path (default: <target>.minisig)")
	flag.StringVar(&keysGoPath, "keys-go", filepath.Join("internal", "runtimes", "keys.go"), "Output Go file with embedded dual public keys")
	flag.StringVar(&signFile, "sign-file", "", "Sign a single file (e.g. SHA256SUMS.txt) without modifying keys.go")
	flag.StringVar(&verifyFile, "verify-file", "", "Verify a single file against its .minisig using embedded TrustedPublicKeys")
	flag.StringVar(&keyFile, "key-file", "", "Optional explicit private key file path for -sign-file")
	flag.BoolVar(&useSpare, "use-spare", false, "Sign with the spare rotation key instead of current key")
	flag.Parse()

	if verifyFile != "" {
		runVerifyFile(verifyFile, sigPath)
		return
	}
	if signFile != "" {
		runSignFile(signFile, sigPath, keysDir, keyFile, useSpare)
		return
	}

	if sigPath == "" {
		sigPath = "runtimes.json.minisig"
	}

	if err := os.MkdirAll(keysDir, 0o700); err != nil {
		fatalf("mkdir %s: %v", keysDir, err)
	}

	currKeyPath := filepath.Join(keysDir, "minisign-current.key")
	spareKeyPath := filepath.Join(keysDir, "minisign-spare.key")

	currKP := loadOrCreateKey(currKeyPath)
	spareKP := loadOrCreateKey(spareKeyPath)

	currPub := runtimes.FormatMinisignPublicKey(currKP.KeyID, currKP.PublicKey)
	sparePub := runtimes.FormatMinisignPublicKey(spareKP.KeyID, spareKP.PublicKey)

	// Also save .pub copies inside .local/keys for convenience.
	_ = os.WriteFile(filepath.Join(keysDir, "minisign-current.pub"), []byte("untrusted comment: SleekLocal current public key\n"+currPub+"\n"), 0o600)
	_ = os.WriteFile(filepath.Join(keysDir, "minisign-spare.pub"), []byte("untrusted comment: SleekLocal spare rotation public key\n"+sparePub+"\n"), 0o600)

	keysGo := fmt.Sprintf(`package runtimes

// TrustedPublicKeys embeds TWO Minisign Ed25519 public keys (current + spare)
// for zero-breakage key rotation.
// Private keys live strictly offline / in gitignored .local/keys/.
var TrustedPublicKeys = []string{
	%q, // Key 1: current signing key
	%q, // Key 2: spare rotation key
}
`, currPub, sparePub)

	if err := os.WriteFile(keysGoPath, []byte(keysGo), 0o644); err != nil {
		fatalf("write %s: %v", keysGoPath, err)
	}

	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		fatalf("read %s: %v", manifestPath, err)
	}

	signer := currKP
	label := "current"
	if useSpare {
		signer = spareKP
		label = "spare"
	}
	trustedComment := fmt.Sprintf("timestamp:%d\tfile:%s\tkey:%s", time.Now().UTC().Unix(), filepath.Base(manifestPath), label)
	sigBytes, err := runtimes.SignMinisign(manifestBytes, signer, "SleekLocal runtimes.json minisign signature", trustedComment)
	if err != nil {
		fatalf("sign manifest: %v", err)
	}
	if err := os.WriteFile(sigPath, sigBytes, 0o644); err != nil {
		fatalf("write %s: %v", sigPath, err)
	}

	// Self-verify immediately.
	idx, comment, err := runtimes.VerifyMinisignAny(manifestBytes, sigBytes, []string{currPub, sparePub})
	if err != nil {
		fatalf("self-verify failed: %v", err)
	}
	fmt.Printf("Signed %s -> %s with %s key (verified against embedded key #%d: %s)\n", manifestPath, sigPath, label, idx+1, comment)
	fmt.Printf("  Current pubkey: %s\n", currPub)
	fmt.Printf("  Spare pubkey:   %s\n", sparePub)
}

func runSignFile(targetPath, sigPath, keysDir, keyFile string, useSpare bool) {
	if sigPath == "" {
		sigPath = targetPath + ".minisig"
	}
	var (
		kp    runtimes.MinisignPrivateKey
		label string
		err   error
	)
	if envKey := strings.TrimSpace(os.Getenv("SLEEK_MINISIGN_KEY")); envKey != "" && keyFile == "" {
		kp, err = runtimes.ParseDevPrivateKey(envKey)
		if err != nil {
			fatalf("parse SLEEK_MINISIGN_KEY env: %v", err)
		}
		label = "env"
	} else {
		if keyFile == "" {
			if useSpare {
				keyFile = filepath.Join(keysDir, "minisign-spare.key")
				label = "spare"
			} else {
				keyFile = filepath.Join(keysDir, "minisign-current.key")
				label = "current"
			}
		} else {
			label = filepath.Base(keyFile)
		}
		raw, rErr := os.ReadFile(keyFile)
		if rErr != nil {
			fatalf("read private key %s: %v", keyFile, rErr)
		}
		kp, err = runtimes.ParseDevPrivateKey(string(raw))
		if err != nil {
			fatalf("parse private key %s: %v", keyFile, err)
		}
	}

	payload, err := os.ReadFile(targetPath)
	if err != nil {
		fatalf("read %s: %v", targetPath, err)
	}
	base := filepath.Base(targetPath)
	trustedComment := fmt.Sprintf("timestamp:%d\tfile:%s\tkey:%s", time.Now().UTC().Unix(), base, label)
	sigBytes, err := runtimes.SignMinisign(payload, kp, fmt.Sprintf("SleekLocal %s minisign signature", base), trustedComment)
	if err != nil {
		fatalf("sign %s: %v", targetPath, err)
	}
	if err := os.WriteFile(sigPath, sigBytes, 0o644); err != nil {
		fatalf("write %s: %v", sigPath, err)
	}

	idx, comment, err := runtimes.VerifyMinisignAny(payload, sigBytes, runtimes.TrustedPublicKeys)
	if err != nil {
		fatalf("self-verify against embedded TrustedPublicKeys failed: %v", err)
	}
	fmt.Printf("Signed %s -> %s (verified against embedded key #%d: %s)\n", targetPath, sigPath, idx+1, comment)
}

func runVerifyFile(targetPath, sigPath string) {
	if sigPath == "" {
		sigPath = targetPath + ".minisig"
	}
	payload, err := os.ReadFile(targetPath)
	if err != nil {
		fatalf("read %s: %v", targetPath, err)
	}
	sigBytes, err := os.ReadFile(sigPath)
	if err != nil {
		fatalf("read %s: %v", sigPath, err)
	}
	idx, comment, err := runtimes.VerifyMinisignAny(payload, sigBytes, runtimes.TrustedPublicKeys)
	if err != nil {
		fatalf("verification failed for %s: %v", targetPath, err)
	}
	fmt.Printf("Verified %s with %s (embedded key #%d: %s)\n", targetPath, sigPath, idx+1, comment)
}

func loadOrCreateKey(path string) runtimes.MinisignPrivateKey {
	if raw, err := os.ReadFile(path); err == nil {
		kp, err := runtimes.ParseDevPrivateKey(string(raw))
		if err != nil {
			fatalf("parse %s: %v", path, err)
		}
		return kp
	}
	kp, err := runtimes.GenerateMinisignKeyPair()
	if err != nil {
		fatalf("generate keypair: %v", err)
	}
	if err := os.WriteFile(path, []byte(runtimes.EncodeDevPrivateKey(kp)), 0o600); err != nil {
		fatalf("write %s: %v", path, err)
	}
	return kp
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "sign-manifest error: "+format+"\n", args...)
	os.Exit(1)
}
