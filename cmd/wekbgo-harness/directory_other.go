//go:build !windows

package main

import "golang.org/x/sys/unix"

func checkDirectory(dir string) error {
	return unix.Access(dir, unix.R_OK|unix.W_OK|unix.X_OK)
}
