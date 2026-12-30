//go:build !linux && !windows

package info

func resident() uint64 { return 0 }
