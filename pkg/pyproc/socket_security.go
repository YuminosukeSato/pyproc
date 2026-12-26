package pyproc

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

// SocketSecurityConfig defines security settings for Unix domain sockets
type SocketSecurityConfig struct {
	// SocketDir is the directory where socket files will be created
	// Default: /run/pyproc if running as root, /tmp/pyproc otherwise
	SocketDir string

	// SocketPerms defines the permissions for socket files
	// Default: 0600 (read/write for owner only)
	SocketPerms os.FileMode

	// DirPerms defines the permissions for the socket directory
	// Default: 0750 (rwxr-x--- for owner and group)
	DirPerms os.FileMode

	// AllowedUIDs is a list of UIDs that are allowed to connect
	// If empty, any UID can connect (but still verified)
	AllowedUIDs []uint32

	// AllowedGIDs is a list of GIDs that are allowed to connect
	// If empty, any GID can connect (but still verified)
	AllowedGIDs []uint32

	// RequireSameUser if true, only allows connections from the same UID as the server
	RequireSameUser bool
}

// DefaultSocketSecurityConfig returns the default security configuration
func DefaultSocketSecurityConfig() SocketSecurityConfig {
	defaults := SocketSecurityConfig{
		SocketPerms:     0600,
		DirPerms:        0750,
		RequireSameUser: true,
	}

	// Use /run/pyproc if we have permissions, otherwise fallback to /tmp/pyproc
	if os.Geteuid() == 0 {
		defaults.SocketDir = "/run/pyproc"
	} else {
		defaults.SocketDir = filepath.Join(os.TempDir(), "pyproc")
	}

	return defaults
}

// SecureSocketPath creates a secure directory for socket files and returns the
// path for socketName inside it. The directory must be a real directory owned by
// the current user, socketName must be a plain file name, and an existing entry
// is only removed when it is a socket.
func SecureSocketPath(config SocketSecurityConfig, socketName string) (string, error) {
	if socketName == "" || socketName == "." || socketName == ".." || socketName != filepath.Base(socketName) {
		return "", fmt.Errorf("invalid socket name %q", socketName)
	}

	// Create the socket directory with proper permissions
	if err := os.MkdirAll(config.SocketDir, config.DirPerms); err != nil {
		return "", fmt.Errorf("failed to create socket directory %s: %w", config.SocketDir, err)
	}

	// The default directory lives under a world-writable parent, so another user
	// may have created it (or a symlink) first.
	if err := verifySocketDir(config.SocketDir); err != nil {
		return "", err
	}

	// Set directory permissions explicitly (in case it already existed)
	if err := os.Chmod(config.SocketDir, config.DirPerms); err != nil {
		return "", fmt.Errorf("failed to set permissions on socket directory: %w", err)
	}

	socketPath := filepath.Join(config.SocketDir, socketName)

	// Remove existing socket file if it exists
	if err := removeStaleSocket(socketPath); err != nil {
		return "", err
	}

	return socketPath, nil
}

// verifySocketDir checks that socketDir is a real directory owned by the current user.
func verifySocketDir(socketDir string) error {
	dirInfo, err := os.Lstat(socketDir)
	if err != nil {
		return fmt.Errorf("failed to stat socket directory: %w", err)
	}
	if !dirInfo.IsDir() {
		return fmt.Errorf("socket directory %s is not a directory", socketDir)
	}
	dirStat, ok := dirInfo.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("failed to determine owner of socket directory %s", socketDir)
	}
	if dirStat.Uid != uint32(os.Geteuid()) {
		return fmt.Errorf("socket directory %s is owned by uid %d, not the current user", socketDir, dirStat.Uid)
	}
	return nil
}

// SetSocketPermissions sets the appropriate permissions on a socket file
func SetSocketPermissions(socketPath string, perms os.FileMode) error {
	return os.Chmod(socketPath, perms)
}

// peerCredentials returns the credentials of the process on the other end of conn.
func peerCredentials(conn net.Conn) (*PeerCredentials, error) {
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return nil, errors.New("connection is not a Unix domain socket")
	}

	// Get the underlying file descriptor
	rawConn, err := unixConn.SyscallConn()
	if err != nil {
		return nil, fmt.Errorf("failed to get raw connection: %w", err)
	}

	var peer *PeerCredentials
	var lookupErr error

	err = rawConn.Control(func(socketFD uintptr) {
		peer, lookupErr = peerCredentialsFromFD(int(socketFD))
	})
	if err != nil {
		return nil, fmt.Errorf("failed to control connection: %w", err)
	}
	if lookupErr != nil {
		return nil, fmt.Errorf("failed to get peer credentials: %w", lookupErr)
	}
	if peer == nil {
		return nil, errors.New("peer credentials are nil")
	}
	return peer, nil
}

// VerifyPeerCredentials verifies the credentials of a peer connection using SO_PEERCRED
func VerifyPeerCredentials(conn net.Conn, config SocketSecurityConfig) error {
	peer, err := peerCredentials(conn)
	if err != nil {
		return err
	}

	// Verify credentials against configuration
	if config.RequireSameUser {
		currentUID := uint32(os.Geteuid())
		if peer.UID != currentUID {
			return fmt.Errorf("peer UID %d does not match server UID %d", peer.UID, currentUID)
		}
	}

	// Check allowed UIDs if specified
	if len(config.AllowedUIDs) > 0 {
		hasAllowedUID := false
		for _, allowedUID := range config.AllowedUIDs {
			if peer.UID == allowedUID {
				hasAllowedUID = true
				break
			}
		}
		if !hasAllowedUID {
			return fmt.Errorf("peer UID %d is not in allowed list", peer.UID)
		}
	}

	// Check allowed GIDs if specified
	if len(config.AllowedGIDs) > 0 {
		hasAllowedGID := false
		for _, allowedGID := range config.AllowedGIDs {
			if peer.GID == allowedGID {
				hasAllowedGID = true
				break
			}
		}
		if !hasAllowedGID {
			return fmt.Errorf("peer GID %d is not in allowed list", peer.GID)
		}
	}

	return nil
}

// peerCredentialsFromFD is implemented in platform-specific files:
// - socket_security_linux.go for Linux (using SO_PEERCRED)
// - socket_security_darwin.go for macOS (using LOCAL_PEERCRED)

// SecureListener creates a Unix domain socket listener with security features
type SecureListener struct {
	net.Listener
	config SocketSecurityConfig
}

// NewSecureListener creates a new secure Unix domain socket listener
func NewSecureListener(socketPath string, config SocketSecurityConfig) (*SecureListener, error) {
	// Create secure socket path
	securePath, err := SecureSocketPath(config, filepath.Base(socketPath))
	if err != nil {
		return nil, err
	}

	// Create the listener
	listener, err := net.Listen("unix", securePath)
	if err != nil {
		return nil, fmt.Errorf("failed to create listener: %w", err)
	}

	// Set socket permissions
	if err := SetSocketPermissions(securePath, config.SocketPerms); err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("failed to set socket permissions: %w", err)
	}

	return &SecureListener{
		Listener: listener,
		config:   config,
	}, nil
}

// Accept returns the next connection whose peer credentials are allowed.
// Connections from other peers are closed and skipped, so a rejected client
// cannot stop a server loop that treats Accept errors as fatal.
func (l *SecureListener) Accept() (net.Conn, error) {
	for {
		peerConn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if err := VerifyPeerCredentials(peerConn, l.config); err != nil {
			_ = peerConn.Close()
			continue
		}
		return peerConn, nil
	}
}
