#!/bin/bash
#
# go install github.com/tc-hib/go-winres@latest
# sudo apt install jq wixl msitools gh
# go install github.com/mevdschee/simplysign-go/cmd/ssctl@latest
#
# Code signing uses ssctl (github.com/mevdschee/simplysign-go) with the Certum
# certificate of Maussoft B.V., whose key stays in the Certum cloud
# (SimplySign). Run "ssctl login" first, with a token from the SimplySign
# mobile app. ssctl adds the intermediate CA and a Certum timestamp by itself,
# and needs neither SimplySign Desktop nor its PKCS#11 library.
#
# Releases a new version of dict4win:
#
#   ./release.sh          # 0.1.0 -> 0.1.1 (build, the default)
#   ./release.sh minor    # 0.1.1 -> 0.2.0
#   ./release.sh major    # 0.2.0 -> 1.0.0
#   ./release.sh msi      # only build the MSI of the current version
#   ./release.sh linux    # only build the Linux files of the current version
#
# The version is file_version in winres/winres.json, as
# "major.minor.build.revision". Windows Installer only compares the first
# three numbers, so every release raises at least the build. The revision
# goes up on every release as well.
#
# dict4win is two programs: dict4win.exe is the window and dict4win-cli.exe the
# command line. The script builds dist/dict4win-<version>-amd64.msi, which
# installs both, the portable dist/dict4win-<version>-amd64.exe and
# dist/dict4win-cli-<version>-amd64.exe (the same exes the MSI installs), the
# portable dist/dict4win-<version>-arm64.exe and
# dist/dict4win-cli-<version>-arm64.exe (wixl cannot build an arm64 MSI;
# Windows 11 on ARM runs the amd64 one emulated), dict4win for Linux
# (dist/dict4win-<version>-linux-amd64 and -arm64), the Linux command line
# (dist/dict4win-cli-<version>-linux-amd64 and -arm64), a .deb of both for
# each arch (dist/dict4win_<version>_<arch>.deb, which depends on GTK 4, the
# X11 libraries and parec) and dist/SHA256SUMS, commits and pushes the
# version bump and creates the GitHub release v<version> with those files.
# "linux" only builds the Linux files, in dist/linux, without the tests, the
# Windows files or signing, and needs only go, jq and dpkg-deb. With "msi" it stops after building: nothing is changed,
# committed or published, which is for trying the installer.
set -e
cd "$(dirname "$0")"

part=${1:-build}
case $part in major | minor | build | msi | linux) ;; *)
	echo "usage: $0 [major|minor|build|msi|linux]" >&2
	exit 1
	;;
esac
# linuxFiles builds the Linux files of $version into $1 and lists them in
# $linux: dict4win and dict4win-cli for amd64 and arm64, without CGo (GTK
# and Xlib are loaded at run time), and a .deb of both for each arch.
linuxFiles() {
	local out=$1 arch bin cli root deb
	linux=
	GOOS=linux go vet ./...
	for arch in amd64 arm64; do
		bin=$out/dict4win-$version-linux-$arch
		cli=$out/dict4win-cli-$version-linux-$arch
		CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags="-s -w -X main.version=$version" -o $bin ./cmd/dict4win
		CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -trimpath -ldflags="-s -w -X main.version=$version" -o $cli ./cmd/dict4win-cli

		root=$out/deb-$arch
		install -Dm755 $bin $root/usr/bin/dict4win
		install -Dm755 $cli $root/usr/bin/dict4win-cli
		install -Dm644 installer/dict4win.desktop $root/usr/share/applications/dict4win.desktop
		install -Dm644 winres/icon.png $root/usr/share/icons/hicolor/256x256/apps/dict4win.png
		for s in 48 32 24 16; do
			install -Dm644 winres/icon$s.png $root/usr/share/icons/hicolor/${s}x$s/apps/dict4win.png
		done
		install -Dm644 LICENSE $root/usr/share/doc/dict4win/copyright
		mkdir $root/DEBIAN
		cat >$root/DEBIAN/control <<-EOF
			Package: dict4win
			Version: $version
			Architecture: $arch
			Maintainer: Maurits van der Schee <maurits@vdschee.nl>
			Depends: libgtk-4-1 (>= 4.12), libx11-6, libxtst6, libxext6, pulseaudio-utils
			Section: sound
			Priority: optional
			Installed-Size: $(du -sk --exclude=DEBIAN $root | cut -f1)
			Homepage: https://github.com/maussoft/dict4win
			Description: types what you say, or takes meeting notes
			 dict4win sits in the tray and either types what you say in the active
			 window (X11), or writes meeting notes of the microphone and the
			 speakers to a text file. dict4win-cli recognizes sound files, the
			 microphone or the speakers from the command line. Recognition runs
			 on the computer; the speech engine is downloaded on first use.
		EOF
		deb=$out/dict4win_${version}_$arch.deb
		dpkg-deb --root-owner-group -Zxz --build $root $deb >/dev/null
		rm -r $root
		linux="$linux $bin $cli $deb"
	done
}

# Only the Linux files of the current version: nothing is signed, changed,
# committed or published.
if [ $part = linux ]; then
	version=$(jq -r '.RT_VERSION["#1"]["0000"].info["0409"].ProductVersion' winres/winres.json)
	rm -rf dist/linux && mkdir -p dist/linux
	linuxFiles dist/linux
	(cd dist/linux && for f in $linux; do sha256sum "$(basename $f)"; done >SHA256SUMS)
	ls -l $linux
	exit 0
fi

if [ $part != msi ] && [ -n "$(git status --porcelain)" ]; then
	echo "working tree not clean, commit first" >&2
	exit 1
fi

# Code signing, required for a release, optional for "msi".
signing=1
if ! command -v ssctl >/dev/null || ! ssctl info >/dev/null; then
	[ $part = msi ] || {
		echo "cannot sign: install ssctl and run \"ssctl login\", see the top of $0" >&2
		exit 1
	}
	echo "warning: building unsigned, ssctl not found or not logged in" >&2
	signing=
fi
sign() {
	[ -n "$signing" ] || return 0
	ssctl sign --name dict4win --url https://github.com/maussoft/dict4win "$1"
}

# Bump the version, which both programs have.
json=winres/winres.json
clijson=winres/cli.json
ver=$(jq -r '.RT_VERSION["#1"]["0000"].fixed.file_version' $json)
IFS=. read -r major minor build revision <<<"$ver"
case $part in
major) major=$((major + 1)) minor=0 build=0 ;;
minor) minor=$((minor + 1)) build=0 ;;
build) build=$((build + 1)) ;;
esac
[ $part = msi ] || revision=$((revision + 1))
version=$major.$minor.$build
if [ $part != msi ]; then
	for f in $json $clijson; do
		jq --arg v "$version" --arg fv "$version.$revision" '
		  .RT_VERSION["#1"]["0000"].fixed.file_version = $fv |
		  .RT_VERSION["#1"]["0000"].fixed.product_version = $fv |
		  .RT_VERSION["#1"]["0000"].info["0409"].FileVersion = $v |
		  .RT_VERSION["#1"]["0000"].info["0409"].ProductVersion = $v
		' $f >$f.tmp && mv $f.tmp $f
	done
	echo "Releasing dict4win $version (revision $revision)"
fi

# Build the exes: icon, manifest and version info (the rsrc_windows_*.syso
# files next to the code, not committed) and the version, which the About
# window and "dict4win-cli version" show. The window is built with
# -H windowsgui, so that Windows gives it no console; the command line is a
# console program.
~/go/bin/go-winres make --in $json --arch amd64,arm64 --out cmd/dict4win/rsrc
~/go/bin/go-winres make --in $clijson --arch amd64,arm64 --out cmd/dict4win-cli/rsrc
go test ./...
GOOS=windows go vet ./...
rm -rf dist && mkdir dist
flags="-s -w -X main.version=$version"
arm=dist/dict4win-$version-arm64.exe
armcli=dist/dict4win-cli-$version-arm64.exe
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="$flags -H=windowsgui" -o dist/dict4win.exe ./cmd/dict4win
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="$flags" -o dist/dict4win-cli.exe ./cmd/dict4win-cli
GOOS=windows GOARCH=arm64 go build -trimpath -ldflags="$flags -H=windowsgui" -o $arm ./cmd/dict4win
GOOS=windows GOARCH=arm64 go build -trimpath -ldflags="$flags" -o $armcli ./cmd/dict4win-cli
linuxFiles dist
# Sign the exes before the MSI is built, so the MSI installs the signed exes.
sign dist/dict4win.exe
sign dist/dict4win-cli.exe
sign $arm
sign $armcli

# Build the MSI.
msi=dist/dict4win-$version-amd64.msi
go run ./tools/mkico dist/dict4win.ico winres/icon.png winres/icon48.png winres/icon32.png winres/icon24.png winres/icon20.png winres/icon16.png
wixl -a x64 -D Version="$version" -D FileVersion="$version.$revision" \
	-D ExePath=dist/dict4win.exe -D CliPath=dist/dict4win-cli.exe -D IconPath=dist/dict4win.ico \
	-o $msi installer/dict4win.wxs

# wixl removes the old version right after InstallValidate, outside the
# installation transaction: if the new install then fails, nothing is left.
# Move RemoveExistingProducts after InstallInitialize, so a failed upgrade
# rolls back to the old version (WiX: Schedule="afterInstallInitialize").
msiinfo export $msi InstallExecuteSequence >dist/seq.idt
sed -i 's/^RemoveExistingProducts\t\t1401\r\?$/RemoveExistingProducts\t\t1501\r/' dist/seq.idt
grep -q $'^RemoveExistingProducts\t\t1501\r$' dist/seq.idt
# wixl has no Environment element. Add the table for it, and the two actions
# that read it: the folder of dict4win.exe is added to the PATH of the computer
# on install ("=" sets, "*" is the system environment, "[~];" appends) and
# taken out on uninstall ("-"). The component is in installer/dict4win.wxs.
printf 'RemoveEnvironmentStrings\t\t3300\r\nWriteEnvironmentStrings\t\t5200\r\n' >>dist/seq.idt
msibuild $msi -i dist/seq.idt
printf 'Environment\tName\tValue\tComponent_\r\ns72\tl255\tL255\ts72\r\nEnvironment\tEnvironment\r\nSystemPath\t=-*PATH\t[~];[INSTALLDIR]\tSystemPath\r\n' >dist/env.idt
msibuild $msi -i dist/env.idt
msiinfo export $msi Environment | grep -q $'^SystemPath\t=-\*PATH\t'
msiinfo export $msi InstallExecuteSequence | grep -q $'^WriteEnvironmentStrings\t\t5200\r$'
# Uninstalling runs "dict4win-cli.exe uninstall", but an upgrade does not.
msiinfo export $msi InstallExecuteSequence | grep -q $'^Undo\tREMOVE="ALL" AND NOT UPGRADINGPRODUCTCODE\t'
rm dist/seq.idt dist/env.idt
# Both exes must be versioned in the File table, see installer/dict4win.wxs.
[ "$(msiinfo export $msi File | grep -c $'\t'"$version.$revision"$'\t')" = 2 ]
# Sign the MSI last, any change to it after this breaks the signature.
sign $msi

# The portable amd64 exes and the checksums.
exe=dist/dict4win-$version-amd64.exe
cli=dist/dict4win-cli-$version-amd64.exe
cp dist/dict4win.exe $exe
cp dist/dict4win-cli.exe $cli
(cd dist && sha256sum "$(basename $msi)" "$(basename $exe)" "$(basename $cli)" "$(basename $arm)" "$(basename $armcli)" \
	$(for f in $linux; do basename $f; done) >SHA256SUMS)
ls -l $msi $exe $cli $arm $armcli $linux
cat dist/SHA256SUMS
[ $part != msi ] || exit 0

# Commit, push and publish.
git commit -q -m "Release v$version" $json $clijson
git push
gh release create v$version --title v$version $msi $exe $cli $arm $armcli $linux dist/SHA256SUMS
