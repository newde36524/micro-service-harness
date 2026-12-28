//go:build !darwin

package project

import "syscall"

func birthToken(*syscall.Stat_t) string { return "" }
