//go:build !windows

package main

import "os"

func enableProgressTerminal() (func(), bool) {
	info, err := os.Stdout.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return func() {}, false
	}
	return func() {}, true
}
