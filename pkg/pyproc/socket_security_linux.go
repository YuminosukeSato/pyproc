//go:build linux

package pyproc

import (
	"fmt"
	"syscall"
	"unsafe"
)

// peerCredentialsFromFD retrieves the peer credentials using SO_PEERCRED (Linux-specific)
func peerCredentialsFromFD(socketFD int) (*PeerCredentials, error) {
	kernelCreds := &syscall.Ucred{}
	credentialSize := uint32(syscall.SizeofUcred)

	// Get peer credentials using SO_PEERCRED
	_, _, errno := syscall.Syscall6(
		syscall.SYS_GETSOCKOPT,
		uintptr(socketFD),
		uintptr(syscall.SOL_SOCKET),
		uintptr(syscall.SO_PEERCRED),
		uintptr(unsafe.Pointer(kernelCreds)),
		uintptr(unsafe.Pointer(&credentialSize)),
		0,
	)

	if errno != 0 {
		return nil, fmt.Errorf("getsockopt SO_PEERCRED failed: %v", errno)
	}

	// Convert to platform-independent PeerCredentials
	return &PeerCredentials{
		UID: kernelCreds.Uid,
		GID: kernelCreds.Gid,
		PID: kernelCreds.Pid,
	}, nil
}
