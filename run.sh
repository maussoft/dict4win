#!/bin/bash
#
# go install github.com/tc-hib/go-winres@latest
# sudo apt install wine
#
# Cross compiles dict4win.exe (the icon in the notification area) and
# dict4win-cli.exe (the command line) for Windows and runs one of them with
# Wine:
#
#   ./run.sh                  # the icon in the notification area
#   ./run.sh -langs           # the command line: anything that is no option of the icon
#
# Wine keeps its own %LOCALAPPDATA%: the speech engine is downloaded to
# ~/.wine/drive_c/users/$USER/AppData/Local/dict4win/tinyasr.
# DICT4WIN_THEME=dark shows the dark colours. DICT4WIN_INPUT=speech.mp3
# plays a file as the microphone, and DICT4WIN_MONITOR=other.mp3 (or
# "silence") as the speakers, so that nothing is recorded.
set -e
cd "$(dirname "$0")"

# Check the dependencies.
missing=
command -v go >/dev/null || missing="$missing go"
command -v wine >/dev/null || missing="$missing wine"
winres=$(command -v go-winres || echo ~/go/bin/go-winres)
[ -x "$winres" ] || missing="$missing go-winres"
if [ -n "$missing" ]; then
	echo "missing:$missing" >&2
	echo "install with: sudo apt install golang wine" >&2
	echo "              go install github.com/tc-hib/go-winres@latest" >&2
	exit 1
fi

# Build the exes with icons, manifest and version info. The window is built
# with -H windowsgui, so that Windows gives it no console; the command line
# is a console program.
"$winres" make --in winres/winres.json --arch amd64 --out cmd/dict4win/rsrc
"$winres" make --in winres/cli.json --arch amd64 --out cmd/dict4win-cli/rsrc
GOOS=windows GOARCH=amd64 go build -ldflags=-H=windowsgui -o dict4win.exe ./cmd/dict4win
GOOS=windows GOARCH=amd64 go build -o dict4win-cli.exe ./cmd/dict4win-cli

# Run the one that the arguments are for.
exe=dict4win-cli.exe
case "${1:-}" in "" | --autostart) exe=dict4win.exe ;; esac
exec wine $exe "$@"
