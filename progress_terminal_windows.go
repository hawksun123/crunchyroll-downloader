package main

import (
	"os"
	"syscall"
	"unsafe"
)

const enableVirtualTerminalProcessing = 0x0004

var (
	consoleKernel32 = syscall.NewLazyDLL("kernel32.dll")
	getConsoleMode  = consoleKernel32.NewProc("GetConsoleMode")
	setConsoleMode  = consoleKernel32.NewProc("SetConsoleMode")
)

func enableProgressTerminal() (func(), bool) {
	handle := syscall.Handle(os.Stdout.Fd())
	var originalMode uint32
	ok, _, _ := getConsoleMode.Call(uintptr(handle), uintptr(unsafe.Pointer(&originalMode)))
	if ok == 0 {
		return func() {}, false
	}
	if originalMode&enableVirtualTerminalProcessing != 0 {
		return func() {}, true
	}

	updatedMode := originalMode | enableVirtualTerminalProcessing
	ok, _, _ = setConsoleMode.Call(uintptr(handle), uintptr(updatedMode))
	if ok == 0 {
		return func() {}, false
	}
	return func() {
		setConsoleMode.Call(uintptr(handle), uintptr(originalMode))
	}, true
}
