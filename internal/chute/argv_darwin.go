package chute

import (
	"bytes"
	"encoding/binary"
	"syscall"
	"unsafe"
)

func readProcess(pid int, wantGrokHome bool) launchInfo {
	max, err := syscall.SysctlUint32("kern.argmax")
	if err != nil || max < 4 {
		return launchInfo{}
	}
	mib := [...]int32{1, 49, int32(pid)} // CTL_KERN, KERN_PROCARGS2
	buf := make([]byte, max)
	defer clear(buf)
	n := uintptr(len(buf))
	_, _, errno := syscall.Syscall6(syscall.SYS___SYSCTL, uintptr(unsafe.Pointer(&mib[0])), uintptr(len(mib)),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)), 0, 0)
	if errno != 0 || n < 4 {
		return launchInfo{}
	}

	// The executable path precedes argv and survives a change to argv[0].
	argc := int(binary.NativeEndian.Uint32(buf))
	exe, raw, ok := bytes.Cut(buf[4:n], []byte{0})
	if !ok || argc > len(raw) {
		return launchInfo{}
	}
	raw = bytes.TrimLeft(raw, "\x00")
	info := launchInfo{executable: string(exe)}
	for range argc {
		arg, tail, ok := bytes.Cut(raw, []byte{0})
		if !ok {
			return launchInfo{}
		}
		info.args = append(info.args, string(arg))
		raw = tail
	}
	if wantGrokHome {
		info.grokHome = findGrokHome(raw)
	}
	return info
}
