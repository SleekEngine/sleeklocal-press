//go:build windows

package supervisor

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

const cryptProtectUIForbidden = 0x1

var (
	modCrypt32             = windows.NewLazySystemDLL("crypt32.dll")
	procCryptProtectData   = modCrypt32.NewProc("CryptProtectData")
	procCryptUnprotectData = modCrypt32.NewProc("CryptUnprotectData")
)

type dataBlob struct {
	cbData uint32
	pbData *byte
}

// ProtectBytes encrypts plaintext bytes for the current Windows user via DPAPI (CryptProtectData).
func ProtectBytes(plain []byte) ([]byte, error) {
	if len(plain) == 0 {
		return nil, errors.New("cannot DPAPI-protect empty payload")
	}
	inBlob := dataBlob{
		cbData: uint32(len(plain)),
		pbData: &plain[0],
	}
	var outBlob dataBlob
	r1, _, err := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(&inBlob)),
		0,
		0,
		0,
		0,
		uintptr(cryptProtectUIForbidden),
		uintptr(unsafe.Pointer(&outBlob)),
	)
	if r1 == 0 {
		return nil, fmt.Errorf("CryptProtectData: %w", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.pbData)))

	cipher := unsafe.Slice(outBlob.pbData, outBlob.cbData)
	out := make([]byte, len(cipher))
	copy(out, cipher)
	return out, nil
}

// UnprotectBytes decrypts DPAPI ciphertext bytes for the current Windows user (CryptUnprotectData).
func UnprotectBytes(cipher []byte) ([]byte, error) {
	if len(cipher) == 0 {
		return nil, errors.New("cannot DPAPI-unprotect empty payload")
	}
	inBlob := dataBlob{
		cbData: uint32(len(cipher)),
		pbData: &cipher[0],
	}
	var outBlob dataBlob
	r1, _, err := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&inBlob)),
		0,
		0,
		0,
		0,
		uintptr(cryptProtectUIForbidden),
		uintptr(unsafe.Pointer(&outBlob)),
	)
	if r1 == 0 {
		return nil, fmt.Errorf("CryptUnprotectData: %w", err)
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(outBlob.pbData)))

	plain := unsafe.Slice(outBlob.pbData, outBlob.cbData)
	out := make([]byte, len(plain))
	copy(out, plain)
	return out, nil
}

// Secrets stores user-only DPAPI-encrypted local credentials in <SLPRESS_HOME>\secrets.dpapi.
type Secrets struct {
	MariaDBRootPassword string `json:"mariadb_root_password"`
}

// LoadOrCreateSecrets decrypts <SLPRESS_HOME>\secrets.dpapi or generates and encrypts a strong random MariaDB root password.
func LoadOrCreateSecrets(secretsPath string) (Secrets, error) {
	raw, err := os.ReadFile(secretsPath)
	if err == nil {
		plain, decErr := UnprotectBytes(raw)
		if decErr != nil {
			return Secrets{}, fmt.Errorf("decrypt %s: %w", secretsPath, decErr)
		}
		var sec Secrets
		if err := json.Unmarshal(plain, &sec); err != nil {
			return Secrets{}, fmt.Errorf("decode decrypted %s: %w", secretsPath, err)
		}
		if sec.MariaDBRootPassword == "" {
			return Secrets{}, fmt.Errorf("%s is missing mariadb_root_password", secretsPath)
		}
		return sec, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return Secrets{}, fmt.Errorf("read %s: %w", secretsPath, err)
	}

	pwBytes := make([]byte, 24)
	if _, err := rand.Read(pwBytes); err != nil {
		return Secrets{}, fmt.Errorf("generate random mariadb root password: %w", err)
	}
	sec := Secrets{
		MariaDBRootPassword: hex.EncodeToString(pwBytes),
	}
	plain, err := json.Marshal(sec)
	if err != nil {
		return Secrets{}, err
	}
	cipher, err := ProtectBytes(plain)
	if err != nil {
		return Secrets{}, fmt.Errorf("protect secrets.dpapi: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(secretsPath), 0o700); err != nil {
		return Secrets{}, err
	}
	tmp := secretsPath + ".tmp"
	if err := os.WriteFile(tmp, cipher, 0o600); err != nil {
		return Secrets{}, fmt.Errorf("write temp secrets.dpapi: %w", err)
	}
	if err := os.Rename(tmp, secretsPath); err != nil {
		_ = os.Remove(tmp)
		return Secrets{}, fmt.Errorf("commit secrets.dpapi: %w", err)
	}
	return sec, nil
}
