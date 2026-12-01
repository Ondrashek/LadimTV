#!/bin/sh
set -eu

project=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
go_cache=
if [ "${1:-}" = --bootstrap-go ] && ! command -v go >/dev/null 2>&1; then
    if [ -x /usr/local/go/bin/go ]; then
        export PATH="/usr/local/go/bin:$PATH"
    else
        go_cache="${XDG_CACHE_HOME:-$HOME/.cache}/ladimtv"
        mkdir -p "$go_cache"
    fi
fi

work=$(mktemp -d "${go_cache:-${TMPDIR:-/tmp}}/ladimtv-build.XXXXXX")
partial=
trap 'rm -rf -- "$work"; if [ -n "$partial" ]; then rm -f -- "$partial"; fi' EXIT
trap 'exit 1' HUP INT TERM

if [ -n "$go_cache" ]; then
    # Official Go archives and checksums from https://go.dev/dl/.
    go_release=go1.26.0
    case $(uname -m) in
        x86_64) go_arch=amd64; go_sha256=aac1b08a0fb0c4e0a7c1555beb7b59180b05dfc5a3d62e40e9de90cd42f88235 ;;
        aarch64) go_arch=arm64; go_sha256=bd03b743eb6eb4193ea3c3fd3956546bf0e3ca5b7076c8226334afe6b75704cd ;;
        *) printf '%s\n' 'Install Go in WSL for this architecture and rerun the build.' >&2; exit 1 ;;
    esac
    go_archive="$go_release.linux-$go_arch.tar.gz"
    go_install="$go_cache/$go_release-linux-$go_arch"
    if [ ! -x "$go_install/bin/go" ]; then
        printf 'Downloading %s into the WSL cache...\n' "$go_archive" >&2
        curl -fsSL --retry 2 "https://go.dev/dl/$go_archive" -o "$work/$go_archive"
        printf '%s  %s\n' "$go_sha256" "$work/$go_archive" | sha256sum -c - >&2
        tar -xzf "$work/$go_archive" -C "$work"
        mv -T "$work/go" "$go_install" || test -x "$go_install/bin/go"
    fi
    export PATH="$go_install/bin:$PATH"
fi

mkdir -p "$work/target/bin" "$work/spk/scripts" "$project/dist"
cd "$project"
build_time=$(date -u +%Y-%m-%dT%H:%M:%SZ)
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOAMD64=v1 go build -trimpath -ldflags="-s -w -X main.buildTime=$build_time" -o "$work/target/bin/ladimtv" .
chmod 755 "$work/target/bin/ladimtv"
cp synology/LadimTV.sc "$work/target/"
cp synology/start-stop-status "$work/spk/scripts/"
for stage in preinst postinst preuninst postuninst preupgrade postupgrade; do
    install -m 755 synology/lifecycle "$work/spk/scripts/$stage"
done
chmod 755 "$work/spk/scripts/start-stop-status"
cp -R synology/conf "$work/spk/"
cp synology/INFO synology/PACKAGE_ICON.PNG synology/PACKAGE_ICON_256.PNG "$work/spk/"
tar --format=ustar --owner=0 --group=0 -C "$work/target" -czf "$work/spk/package.tgz" bin LadimTV.sc
checksum=$(md5sum "$work/spk/package.tgz")
printf 'checksum="%s"\n' "${checksum%% *}" >> "$work/spk/INFO"
size=$(du -sk "$work/target" | cut -f 1)
printf 'extractsize="%s"\n' "$size" >> "$work/spk/INFO"
version=$(sed -n 's/^version="\(.*\)"$/\1/p' synology/INFO)
output="$project/dist/LadimTV-${version}-geminilake.spk"
partial=$(mktemp "$project/dist/.ladimtv-spk.XXXXXX")
tar --format=ustar --owner=0 --group=0 -C "$work/spk" -cf "$partial" INFO package.tgz scripts conf PACKAGE_ICON.PNG PACKAGE_ICON_256.PNG
chmod 644 "$partial"
mv -f -- "$partial" "$output"
partial=
printf '%s\n' "$output"
