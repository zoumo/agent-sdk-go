package discovery

import (
	"encoding/binary"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	fileSecMagic      = 0x012cc16d
	fileSecHeader     = 44
	aclEntrySize      = 24
	maxACLEntries     = 128
	noACL             = 0xffffffff
	aceKindMask       = 0xf
	aceAllow          = 1
	aceDeny           = 2
	aceInheritOnly    = 1 << 8
	aceReadOnlyRights = 1<<1 | 1<<3 | 1<<7 | 1<<9 | 1<<11 | 1<<20 | 1<<22 | 1<<24
)

func trustedACL(path string) bool {
	name, err := unix.BytePtrFromString(path)
	if err != nil {
		return false
	}
	attrs := unix.Attrlist{Bitmapcount: unix.ATTR_BIT_MAP_COUNT, Commonattr: unix.ATTR_CMN_EXTENDED_SECURITY}
	var buf [12 + fileSecHeader + maxACLEntries*aclEntrySize]byte
	_, _, errno := syscall.Syscall6(syscall.SYS_GETATTRLIST, uintptr(unsafe.Pointer(name)),
		uintptr(unsafe.Pointer(&attrs)), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), unix.FSOPT_NOFOLLOW, 0)
	if errno != 0 {
		return false
	}
	order := binary.NativeEndian
	total := int(order.Uint32(buf[:4]))
	if total < 12 || total > len(buf) {
		return false
	}
	length := int(order.Uint32(buf[8:12]))
	if length == 0 {
		return true
	}
	offset := 4 + int(int32(order.Uint32(buf[4:8])))
	if offset < 12 || length < fileSecHeader || offset > total-length {
		return false
	}
	data := buf[offset : offset+length]
	if order.Uint32(data[:4]) != fileSecMagic {
		return false
	}
	count := order.Uint32(data[36:40])
	if count == noACL {
		return length == fileSecHeader
	}
	if count > maxACLEntries || length != fileSecHeader+int(count)*aclEntrySize {
		return false
	}
	for ace := data[fileSecHeader:]; len(ace) > 0; ace = ace[aclEntrySize:] {
		flags, rights := order.Uint32(ace[16:20]), order.Uint32(ace[20:24])
		switch flags & aceKindMask {
		case aceAllow:
			if flags&aceInheritOnly == 0 && rights&^aceReadOnlyRights != 0 {
				return false
			}
		case aceDeny:
		default:
			return false
		}
	}
	return true
}
