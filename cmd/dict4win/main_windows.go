// Command dict4win is speech to text in the notification area of Windows:
// it types what you say in the active window, or takes meeting notes of
// what you and the others in a call say.
//
//	dict4win [--autostart]
//
// It runs with the rights of an administrator, so that it can type in
// windows of programs that have them too: Windows does not let a program
// type in a window of a program with more rights. Without them it starts
// itself again and Windows asks for them. When it is installed, a scheduled
// task starts it at sign-in with those rights, without asking (see package
// startup). A second dict4win shows where the first one is.
//
// --autostart is how the task starts it: when the user is no administrator
// it ends without a word.
//
// It is built with -ldflags -H=windowsgui: a program with a window, which
// Windows gives no console. The command line is dict4win-cli.
package main

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"github.com/maussoft/dict4win/internal/diag"
	_ "github.com/maussoft/dict4win/internal/speech/tinyasr"
	"github.com/maussoft/dict4win/internal/startup"
	"github.com/maussoft/dict4win/internal/store"
	"github.com/maussoft/dict4win/internal/ui"
	"github.com/maussoft/dict4win/internal/update"
	"github.com/rodrigocfd/windigo/co"
	wui "github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
	"golang.org/x/sys/windows"
)

const appName = "dict4win"

// version is set at build time by release.sh (-ldflags -X main.version=...).
var version = "dev"

func main() {
	args := os.Args[1:]
	var opts ui.Options
	for _, arg := range args {
		switch strings.ToLower(arg) {
		case startup.Flag, "-autostart", "/autostart":
			opts.Autostart = true
		default:
			wui.MsgError(nil, appName, "Unknown argument", arg+"\n\nUsage: dict4win [--autostart]\n\nThe command line is dict4win-cli.")
			os.Exit(2)
		}
	}
	diag.Exit(run(opts, args))
}

func run(opts ui.Options, args []string) int {
	if ui.ShowRunning(!opts.Autostart) {
		return 0
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		if opts.Autostart {
			return 0 // this user is no administrator
		}
		switch err := startElevated(args); {
		case err == nil:
			return 0
		case errors.Is(err, windows.ERROR_CANCELLED):
			return 1 // the user said no to Windows
		default:
			wui.MsgError(nil, appName, "Cannot start as administrator", err.Error())
			return 1
		}
	}
	// Two that start at the same moment: the second waits for the window
	// of the first.
	if _, err := windows.CreateMutex(nil, false, windows.StringToUTF16Ptr(`Local\`+appName)); errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		for i := 0; i < 20 && !ui.ShowRunning(!opts.Autostart); i++ {
			time.Sleep(250 * time.Millisecond)
		}
		return 0
	}

	runtime.LockOSThread() // the Win32 GUI is single-threaded
	diag.Start(appName, version, update.Verify)
	store.UserAgent = appName + "/" + version
	defer func() {
		if r := recover(); r != nil {
			diag.Crash(r, debug.Stack())
			text := fmt.Sprintf("%v\n\n%s", r, debug.Stack())
			fmt.Fprintln(os.Stderr, appName+" crashed:", text)
			wui.MsgError(nil, appName, appName+" crashed", text)
			os.Exit(2)
		}
	}()
	// COM is needed for the folder dialog.
	win.CoInitializeEx(co.COINIT_APARTMENTTHREADED | co.COINIT_DISABLE_OLE1DDE)
	defer win.CoUninitialize()

	return ui.Run(version, opts)
}

// startElevated starts dict4win again with the rights of an administrator;
// Windows asks the user for them.
func startElevated(args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return err
	}
	var params *uint16
	if len(args) > 0 {
		if params, err = windows.UTF16PtrFromString(windows.ComposeCommandLine(args)); err != nil {
			return err
		}
	}
	return windows.ShellExecute(0, verb, file, params, nil, windows.SW_SHOWNORMAL)
}
