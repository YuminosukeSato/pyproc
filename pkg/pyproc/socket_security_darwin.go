//go:build darwin

package pyproc

import (
	"fmt"
	"syscall"
	"unsafe"
)

// peerCredentialsFromFD retrieves the peer credentials using LOCAL_PEERCRED (macOS-specific)
func peerCredentialsFromFD(socketFD int) (*PeerCredentials, error) {
	// On macOS, we use LOCAL_PEERCRED instead of SO_PEERCRED
	// The structure is different: struct xucred instead of struct ucred

	// Note: macOS doesn't provide PID in peer credentials

	type xucred struct {
		version uint32
		uid     uint32
		ngroups int16
		groups  [16]uint32
	}

	const localPeerCred = 0x001 // from sys/un.h
	const solLocal = 0          // from sys/socket.h

	kernelCreds := &xucred{}
	credentialSize := uint32(unsafe.Sizeof(*kernelCreds))

	_, _, errno := syscall.Syscall6(
		syscall.SYS_GETSOCKOPT,
		uintptr(socketFD),
		uintptr(solLocal),
		uintptr(localPeerCred),
		uintptr(unsafe.Pointer(kernelCreds)),
		uintptr(unsafe.Pointer(&credentialSize)),
		0,
	)

	if errno != 0 {
		return nil, fmt.Errorf("getsockopt LOCAL_PEERCRED failed: %v", errno)
	}

	// Convert to platform-independent PeerCredentials
	return &PeerCredentials{
		UID: kernelCreds.uid,
		GID: kernelCreds.groups[0], // Use first group as primary GID
		PID: 0,                     // PID not available on macOS
	}, nil
}
