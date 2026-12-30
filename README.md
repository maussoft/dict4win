# dict4win

Speech to text on your own computer. dict4win sits in the tray and either
types what you say in the window you are working in, or takes meeting notes
of what you and the others in a call say. Recognition runs locally: there is
no account and no cloud, and the sound never leaves the computer.

There are two programs, for Windows and for Linux: `dict4win`, the tray
app (on Linux with GTK 4), and `dict4win-cli`, the command line for sound
files, the microphone and the speakers. Both are written in Go without
CGo, so each is one executable that cross compiles from any platform.

## The tray app

Click the microphone in the tray for the menu. "Type what I say" (or
Ctrl+Win+H on Windows, Ctrl+Super+H on Linux) types the words in the active
window once they are final. A strip at the bottom of the screen shows what
is heard meanwhile. Press the hotkey again to stop.

"Press to type" is for chat boxes and the like: press F9 (or another key
that you choose in the menu), speak, and press it again. dict4win then
finishes the sentence, types it and presses Enter. While it is on, the key
does nothing else in other programs.

"Take meeting notes" listens to the microphone ("Me") and to what the
speakers play ("Others", the people in a call), and writes it to a text
file in Documents/Meeting notes, with the time of each paragraph. When you
stop, the notes open.

The icon is grey when dict4win does not listen, blue while it types and red
while it takes notes. The menu also has the language, the folder of the
notes, "Use less CPU" for slower computers, and starting at sign in.

The speech engine is not part of the program. The first time you use a
language, dict4win asks to download the engine and the model for that
language, 30 to 40 MB, from GitHub. Every file is checked against its
SHA-256 sum, when it is downloaded and each time it is loaded. The files are
kept in the cache folder of the user (`%LOCALAPPDATA%\dict4win` on Windows,
`~/.cache/dict4win` on Linux).

### Windows

dict4win runs as administrator. Windows only lets a program type in windows
of programs with the same rights or less, so without it dict4win could not
type in an elevated terminal or in the settings. The installer (an MSI)
puts it in Program Files and makes it start at sign in through a scheduled
task, without asking for permission each time. Settings are in
`%APPDATA%\dict4win\settings.json`.

### Linux

The release has a .deb for amd64 and arm64 with dict4win and
dict4win-cli, which pulls in what they need:

    sudo apt install ./dict4win_<version>_amd64.deb

dict4win needs a tray that shows StatusNotifierItem icons (KDE, Xfce with
the status notifier plugin, GNOME with the AppIndicator extension), GTK 4,
and `parec` for the sound (`pulseaudio-utils`, which works with PipeWire
too). Typing, the hotkey and the strip with what is heard use X11, through
libX11, libXtst and libXext. On Wayland a program cannot type in other
programs, so there dict4win only takes meeting notes. Settings are in
`~/.config/dict4win/settings.json`.

## The command line

    dict4win-cli [flags] file or folder ...
    dict4win-cli [flags] -mic
    dict4win-cli [flags] -monitor

Every WAV and MP3 file is recognized, folders are searched recursively. Each
line of output is the file name, a tab and the text. With `-json` each line
is a JSON object with the file, its duration, the text and the timed
segments.

`-mic` listens to the default input device and `-monitor` to what the default
output device plays, until Ctrl+C. Final text goes to standard output; the
words that may still change are shown dimmed after them. With `-json` the
events of the recognizer are written as they come.

| Flag       | Default        | Meaning                                                 |
| ---------- | -------------- | ------------------------------------------------------- |
| `-lang`    | `en`           | the language, a code of `-langs`                        |
| `-langs`   |                | list the languages; `*` marks the downloaded ones       |
| `-engine`  | `tinyasr`      | the speech engine                                       |
| `-beam`    | `0`            | beam width: 0 is the default of the engine, 1 is greedy |
| `-j`       | half the cores | files recognized at the same time                       |
| `-json`    | off            | JSON output                                             |
| `-lowcpu`  | off            | live: fewer re-decodes, for slower computers            |

Like the tray app, the command line downloads what it needs on first use.

## Speech engines

Engines are behind a small interface in `internal/speech`, and register
themselves like database drivers. There is one now:
[TinyASR](https://github.com/dkaraush/tinyasr) by Telegram, with INT4
Zipformer models for 94 languages in 37 packs of related languages. dict4win
runs its WebAssembly build in [wazero](https://github.com/tetratelabs/wazero),
a WebAssembly runtime written in Go. The files come from a fixed commit of
the TinyASR repository, with their sums in `internal/speech/tinyasr/tables.go`.

TinyASR recognizes one language at a time and does not guess it: choose the
one that is spoken.

## Speed

On a Ryzen 7 8700G one recognizer handles about 1.5 seconds of audio per
second, and 8 together about 8 seconds. Each takes about 340 MB of memory.
Live recognition uses most of one core, with pauses of a few seconds when a
sentence ends and the recognizer goes over it again; the audio is buffered
meanwhile, so nothing is lost. When you stop, the last pass over the open
sentence can take several seconds.

WebAssembly in wazero is slower than TinyASR built natively. The price buys
programs without CGo that cross compile.

## Build

    go build ./cmd/dict4win ./cmd/dict4win-cli
    GOOS=windows GOARCH=amd64 go build -ldflags=-H=windowsgui ./cmd/dict4win

The Windows UI uses [Windigo](https://github.com/rodrigocfd/windigo) and
records with WASAPI through the syscall package. On Linux it uses
[puregotk](https://github.com/jwijenbergh/puregotk), which loads GTK at run
time, and [systray](https://github.com/fyne-io/systray) for the tray icon
over D-Bus. MP3 files are decoded with go-mp3. `release.sh` builds the MSI,
the Linux binaries and the .deb packages.

## Tests

    go test ./...

The test of the recognizer needs a recording of speech, and the engine files
of its language downloaded (run `dict4win-cli -lang nl` on the recording
once):

    DICT4WIN_AUDIO=$PWD/speech.mp3 go test ./internal/speech/tinyasr

To try the tray apps without speaking, set `DICT4WIN_INPUT` and
`DICT4WIN_MONITOR` to a sound file (or to `silence`): it is played in real
time instead of the microphone and the speakers.

## License

MIT, see LICENSE. TinyASR and its models are Apache-2.0, Silero VAD is MIT;
dict4win does not include them, it downloads them.
