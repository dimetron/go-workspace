#!/bin/sh
# Installs or updates the go-workspace server for the user who runs this. It
# needs no root. Workspaces and settings stay as they are.
#
#   ./install.sh               install and start, or update
#   ./install.sh --uninstall   remove the program; workspaces stay
set -eu
here=$(cd "$(dirname "$0")" && pwd)
lib=$HOME/.local/lib/go-workspace
bin=$HOME/.local/bin
unit=${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user/go-workspace.service
data=${XDG_CONFIG_HOME:-$HOME/.config}/go-workspace
fail() { echo "install.sh: $*" >&2; exit 1; }

[ "$(uname -s)" = Linux ] || fail "this is the server for Linux"
if [ "$(id -u)" = 0 ]; then
  fail "run this as a normal user, not as root: whoever has a link could get the rights of that user.
To make one:  useradd -m -s /bin/bash workspace && loginctl enable-linger workspace
Then log in as that user over SSH (not with su, which has no service manager)."
fi
command -v systemctl >/dev/null || fail "systemd is missing. Without it, start $here/go-workspace-server yourself."
systemctl --user show-environment >/dev/null 2>&1 ||
  fail "the service manager of $(id -un) does not answer. Log in over SSH as this user, not with su or sudo."

if [ "${1:-}" = --uninstall ]; then
  systemctl --user disable --now go-workspace.service 2>/dev/null || true
  rm -rf "$lib" "$unit" "$bin/go-workspace"
  systemctl --user daemon-reload
  echo "Removed. The workspaces are still in $data; delete that folder to remove them too."
  exit 0
fi
[ $# = 0 ] || fail "unknown option $1"

arch=$(cat "$here/ARCH")
[ "$(uname -m)" = "$arch" ] || fail "this package is for $arch, and this machine is $(uname -m)"

# All parts are ready before the server stops.
new=$lib.new
rm -rf "$new"
mkdir -p "$new/linux" "$bin" "$(dirname "$unit")"
cp "$here/go-workspace" "$here/go-workspace-server" "$new/"
if [ -f "$here/linux/image.tar" ]; then
  cp "$here/linux/image.tar" "$new/linux/"
else
  echo "Building the Linux image. This downloads about 700 MB and takes some minutes."
  work=$(mktemp -d "$here/build.XXXXXX")
  trap 'rm -rf "$work"' EXIT
  "$new/go-workspace" run --usb=none --pull=never --cache-dir "$work/cache" -v "$here/src:/src:ro" -v "$work:/out" -v layers:/var/lib/containers \
    "$here/base.tar" sh /src/guest/build-image --build-arg "ALPINE=$(cat "$here/ALPINE")" --build-arg "ARCH=$arch" ||
    fail "the image could not be built"
  mv "$work/image.tar" "$new/linux/image.tar"
fi
chmod 644 "$new/linux/image.tar"
"$new/go-workspace" run --usb=none --net=none --pull=never --cache-dir "$new/linux/cache" "$new/linux/image.tar" true ||
  fail "a workspace cannot run on this machine; see the message above"

systemctl --user stop go-workspace.service 2>/dev/null || true
rm -rf "$lib"
mv "$new" "$lib"
ln -sf "$lib/go-workspace" "$bin/go-workspace"
cp "$here/go-workspace.service" "$unit"
systemctl --user daemon-reload
systemctl --user enable --now go-workspace.service

# Without this, the server would end when the user logs out.
if [ "$(loginctl show-user "$(id -un)" -p Linger --value 2>/dev/null)" != yes ] && ! loginctl enable-linger 2>/dev/null; then
  echo "IMPORTANT: the server ends when you log out, until an administrator runs:  sudo loginctl enable-linger $(id -un)"
fi
i=0
until "$bin/go-workspace" link list >/dev/null 2>&1; do
  i=$((i + 1))
  [ $i -lt 30 ] || fail "the server does not answer; see: systemctl --user status go-workspace, and ~/.local/state/go-workspace/app.log"
  sleep 1
done
echo "The go-workspace server runs, and starts with this machine.

To use it from a Mac, make a link, and paste it in the app under Remote servers:
  $bin/go-workspace link create ADDRESS
ADDRESS is how your Mac reaches this machine, such as its Tailscale address. Port 47600/tcp must be open to it."
