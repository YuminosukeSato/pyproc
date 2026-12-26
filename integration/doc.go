// Package integration contains the Go and Python compatibility tests.
//
// The tests start processes with python3 on PATH and require Unix sockets.
// Run them from the repository root with the locked worker environment:
//
//	uv run --project worker/python --locked go test -race -count=1 ./integration
package integration
