package proc

import "golang.org/x/sys/windows"

func runningDetached() bool {
	window, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow").Call()
	return window == 0
}
