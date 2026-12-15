//go:build windows

package sites

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	fsctlSetReparsePoint    = 0x000900A4
	fsctlGetReparsePoint    = 0x000900A8
	ioReparseTagMountPoint  = 0xA0000003
	maxReparseDataBufferLen = 16 * 1024
)

// IsReparsePoint returns true if path has Win32 FILE_ATTRIBUTE_REPARSE_POINT set (NTFS junction or symlink).
func IsReparsePoint(path string) (bool, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false, err
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return false, os.ErrNotExist
		}
		return false, err
	}
	return (attrs & windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0, nil
}

// CreateJunction creates an NTFS Directory Junction at linkPath pointing to targetDir using pure-Go Win32
// DeviceIoControl(FSCTL_SET_REPARSE_POINT). Requires ZERO Administrator / UAC privileges.
func CreateJunction(linkPath, targetDir string) error {
	absTarget, err := filepath.Abs(targetDir)
	if err != nil {
		return fmt.Errorf("resolve target path: %w", err)
	}
	fi, err := os.Stat(absTarget)
	if err != nil {
		return fmt.Errorf("target directory %s: %w", absTarget, err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("target %s is not a directory", absTarget)
	}

	absLink, err := filepath.Abs(linkPath)
	if err != nil {
		return fmt.Errorf("resolve link path: %w", err)
	}
	if _, err := os.Lstat(absLink); err == nil {
		return fmt.Errorf("mount target %s already exists", absLink)
	}

	if err := os.MkdirAll(filepath.Dir(absLink), 0o700); err != nil {
		return fmt.Errorf("create parent dir for junction: %w", err)
	}
	if err := os.Mkdir(absLink, 0o700); err != nil {
		return fmt.Errorf("create junction placeholder dir %s: %w", absLink, err)
	}

	linkPtr, err := windows.UTF16PtrFromString(absLink)
	if err != nil {
		_ = os.Remove(absLink)
		return err
	}

	h, err := windows.CreateFile(
		linkPtr,
		windows.GENERIC_WRITE,
		0,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		_ = os.Remove(absLink)
		return fmt.Errorf("open junction dir %s: %w", absLink, err)
	}
	handleClosed := false
	defer func() {
		if !handleClosed {
			_ = windows.CloseHandle(h)
		}
	}()

	// Build Windows REPARSE_DATA_BUFFER for IO_REPARSE_TAG_MOUNT_POINT.
	// SubstituteName must use the NT device namespace prefix "\??\".
	subName := `\??\` + absTarget
	printName := absTarget

	subUTF16 := utf16.Encode([]rune(subName))
	printUTF16 := utf16.Encode([]rune(printName))

	subBytesLen := uint16(len(subUTF16) * 2)
	printBytesLen := uint16(len(printUTF16) * 2)

	// PathBuffer layout: SubstituteName + NUL + PrintName + NUL
	pathBufLen := int(subBytesLen) + 2 + int(printBytesLen) + 2
	// Header: ReparseTag(4) + ReparseDataLength(2) + Reserved(2) + MountPointHeader(8) = 16 bytes
	reparseDataLen := uint16(8 + pathBufLen)
	buf := make([]byte, 8+int(reparseDataLen))

	binary.LittleEndian.PutUint32(buf[0:4], ioReparseTagMountPoint)
	binary.LittleEndian.PutUint16(buf[4:6], reparseDataLen)
	binary.LittleEndian.PutUint16(buf[6:8], 0) // Reserved

	binary.LittleEndian.PutUint16(buf[8:10], 0)                 // SubstituteNameOffset
	binary.LittleEndian.PutUint16(buf[10:12], subBytesLen)      // SubstituteNameLength (excluding NUL)
	binary.LittleEndian.PutUint16(buf[12:14], subBytesLen+2)    // PrintNameOffset
	binary.LittleEndian.PutUint16(buf[14:16], printBytesLen)    // PrintNameLength (excluding NUL)

	pos := 16
	for _, u := range subUTF16 {
		binary.LittleEndian.PutUint16(buf[pos:pos+2], u)
		pos += 2
	}
	pos += 2 // NUL terminator
	for _, u := range printUTF16 {
		binary.LittleEndian.PutUint16(buf[pos:pos+2], u)
		pos += 2
	}
	// trailing 2 zero bytes are already zeroed in buf

	var bytesReturned uint32
	if err := windows.DeviceIoControl(
		h,
		fsctlSetReparsePoint,
		&buf[0],
		uint32(len(buf)),
		nil,
		0,
		&bytesReturned,
		nil,
	); err != nil {
		_ = windows.CloseHandle(h)
		handleClosed = true
		_ = os.Remove(absLink)
		return fmt.Errorf("FSCTL_SET_REPARSE_POINT on %s -> %s: %w", absLink, absTarget, err)
	}
	return nil
}

// ReadJunctionTarget reads the target directory of an NTFS junction via FSCTL_GET_REPARSE_POINT.
func ReadJunctionTarget(linkPath string) (string, error) {
	p, err := windows.UTF16PtrFromString(linkPath)
	if err != nil {
		return "", err
	}
	h, err := windows.CreateFile(
		p,
		0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)

	buf := make([]byte, maxReparseDataBufferLen)
	var bytesReturned uint32
	if err := windows.DeviceIoControl(
		h,
		fsctlGetReparsePoint,
		nil,
		0,
		&buf[0],
		uint32(len(buf)),
		&bytesReturned,
		nil,
	); err != nil {
		return "", err
	}
	if bytesReturned < 16 {
		return "", fmt.Errorf("short reparse data buffer (%d bytes)", bytesReturned)
	}
	tag := binary.LittleEndian.Uint32(buf[0:4])
	if tag != ioReparseTagMountPoint {
		return "", fmt.Errorf("not a mount point junction (tag=0x%x)", tag)
	}
	subOff := int(binary.LittleEndian.Uint16(buf[8:10]))
	subLen := int(binary.LittleEndian.Uint16(buf[10:12]))
	start := 16 + subOff
	end := start + subLen
	if start < 16 || end > int(bytesReturned) || subLen%2 != 0 {
		return "", fmt.Errorf("malformed mount point buffer")
	}
	u16 := unsafe.Slice((*uint16)(unsafe.Pointer(&buf[start])), subLen/2)
	target := string(utf16.Decode(u16))
	target = strings.TrimPrefix(target, `\??\`)
	return target, nil
}

// RemoveJunctionOnly unlinks an NTFS junction entry ONLY. It refuses to remove regular directories.
func RemoveJunctionOnly(linkPath string) error {
	isRP, err := IsReparsePoint(linkPath)
	if err != nil {
		return err
	}
	if !isRP {
		return fmt.Errorf("refusing to unlink %s: not an NTFS reparse point / junction", linkPath)
	}
	if err := os.Remove(linkPath); err != nil {
		return fmt.Errorf("unlink junction %s: %w", linkPath, err)
	}
	return nil
}

// SafeRemoveSiteDir recursively removes a site directory tree while strictly checking
// FILE_ATTRIBUTE_REPARSE_POINT BEFORE descending into any subdirectory.
// NTFS junctions are unlinked ONLY via os.Remove (RemoveDirectoryW) — external mounted folders
// are NEVER traversed or modified.
func SafeRemoveSiteDir(root string) error {
	isRP, err := IsReparsePoint(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if isRP {
		return os.Remove(root)
	}

	fi, err := os.Lstat(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !fi.IsDir() {
		clearReadOnly(root)
		return os.Remove(root)
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return fmt.Errorf("read dir %s: %w", root, err)
	}
	for _, ent := range entries {
		child := filepath.Join(root, ent.Name())
		childRP, rpErr := IsReparsePoint(child)
		if rpErr != nil && !errors.Is(rpErr, os.ErrNotExist) {
			return rpErr
		}
		if childRP {
			// CRITICAL INVARIANT: Unlink ONLY the junction entry — NEVER recurse into mounted external folders!
			if err := os.Remove(child); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("unlink junction %s: %w", child, err)
			}
			continue
		}
		if ent.IsDir() {
			if err := SafeRemoveSiteDir(child); err != nil {
				return err
			}
			continue
		}
		clearReadOnly(child)
		if err := os.Remove(child); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove file %s: %w", child, err)
		}
	}

	clearReadOnly(root)
	if err := os.Remove(root); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove dir %s: %w", root, err)
	}
	return nil
}

func clearReadOnly(path string) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return
	}
	if attrs&windows.FILE_ATTRIBUTE_READONLY != 0 {
		_ = windows.SetFileAttributes(p, attrs&^windows.FILE_ATTRIBUTE_READONLY)
	}
}
