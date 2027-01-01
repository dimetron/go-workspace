# The Linux image of every workspace. Add your own tools at the end, then run
# `task app`, or `task build` for the command line only.
#
# Packages of Wolfi belong in apk.list; anything else goes here. The build runs
# in a guest of our own (`task image`), and Docker is not needed for it.
# Wolfi: glibc, small packages, and a rebuild for each fix. It has no releases, so
# the digest pins only the base, as the packages are always the newest.
FROM cgr.dev/chainguard/wolfi-base@sha256:c9fed9cbb8ca6037d15ebc1f6d5f04fbc19be26b558e8f678396a9ada2651f32
USER root
# /root/.local/bin first: tools that install for the user (pip --user, pipx, uv, curl | sh installers) land there.
# /root/go/bin near the end: what `go install` builds. The Go tools of the image come after it,
# so that a newer one of your own is used.
# Other users get their own folders from /etc/profile.d/shell.sh and /etc/zsh/zshenv.
ENV PATH=/root/.local/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:/root/go/bin:/usr/local/lib/go-tools/bin

COPY apk.list /tmp/
# The root filesystem is older than the packages, so its own ones get their fixes too.
# The base takes them from Chainguard's own repository, this is the public one.
RUN echo https://packages.wolfi.dev/os > /etc/apk/repositories && rm -f /etc/apk/keys/chainguard-*
RUN apk upgrade --no-cache && apk add --no-cache $(sed 's/#.*//' /tmp/apk.list) && rm /tmp/apk.list
# The nftables variants of these commands know fewer matches of this kernel.
RUN mkdir -p /usr/local/sbin && for t in iptables ip6tables; do for s in "" -save -restore; do \
      ln -s /usr/sbin/$t-legacy$s /usr/local/sbin/$t$s; done; done

# Wolfi has no packages of these.
RUN set -e; get() { \
      mkdir -p "$3"; curl -fsSL --retry 3 "https://codeload.github.com/$1/tar.gz/$2" | tar -xz --strip-components=1 -C "$3"; }; \
  get ohmyzsh/ohmyzsh fb8eb6ccb610ea99351a3c8bb76d147f2571fd02 /usr/share/oh-my-zsh; \
  p=/usr/share/zsh/plugins; \
  get zsh-users/zsh-autosuggestions 85919cd1ffa7d2d5412f6d3fe437ebdbeeec4fc5 $p/zsh-autosuggestions; \
  get zsh-users/zsh-syntax-highlighting 85d8df2429db0a1eba933f2d4d1f06ed4782f2ae $p/zsh-syntax-highlighting; \
  get zsh-users/zsh-completions 5ba9d709dc8995a18e9c9e7278558e550c833496 /tmp/completions; \
  mkdir -p /usr/share/zsh/site-functions; cp /tmp/completions/src/_* /usr/share/zsh/site-functions/; rm -rf /tmp/completions; \
  helm completion zsh > /usr/share/zsh/site-functions/_helm; k9s completion zsh > /usr/share/zsh/site-functions/_k9s

# arkade installs command line tools and Kubernetes apps: arkade get --help
RUN case $(uname -m) in \
    aarch64) f=arkade-arm64 sum=4e4c9f38155265a88a67b29e740ec12bad97cfe1d9ce122f379f5d7c2622162f ;; \
    x86_64) f=arkade sum=6f90d0e822a17b0849c913ab1d5aacd1e11775d472ddadc9d1974796aea834ee ;; esac && \
  curl -fsSLo /usr/local/bin/arkade https://github.com/alexellis/arkade/releases/download/0.12.3/$f && \
  echo "$sum  /usr/local/bin/arkade" | sha256sum -c - && chmod 755 /usr/local/bin/arkade
RUN arkade completion zsh > /usr/share/zsh/site-functions/_arkade

# oc, the command line of OpenShift: https://mirror.openshift.com/pub/openshift-v4/aarch64/clients/ocp/
# The archive's kubectl is the same program again.
RUN case $(uname -m) in \
    aarch64) a=arm64 sum=4f74c3fcc087c4d02d0cd1d4418c4372456d3d6d292912f9b282b2f0a6999d25 ;; \
    x86_64) a=amd64 sum=41d19c524247a48e845b7f87a298fdaf106c9cb6475083b5e96ebb627417fe54 ;; esac && \
  curl -fsSLo /tmp/oc.tar.gz https://mirror.openshift.com/pub/openshift-v4/$(uname -m)/clients/ocp/5.0.6/openshift-client-linux-$a-rhel9-5.0.6.tar.gz && \
  echo "$sum  /tmp/oc.tar.gz" | sha256sum -c - && \
  tar -xzf /tmp/oc.tar.gz -C /usr/local/bin oc && chown root:root /usr/local/bin/oc && rm /tmp/oc.tar.gz && \
  oc completion zsh > /usr/share/zsh/site-functions/_oc

# Tools for Go that editors ask for: the language server, the debugger, stubs for
# interfaces and the playground. The checksum database of Go checks the downloads.
# No -trimpath: impl finds the standard library through the path that is built in.
RUN set -e; export GOBIN=/usr/local/lib/go-tools/bin GOPATH=/tmp/go GOCACHE=/tmp/go-cache GOFLAGS=-modcacherw CGO_ENABLED=0; \
  for t in golang.org/x/tools/gopls@v0.25.0 github.com/go-delve/delve/cmd/dlv@v1.28.0 \
      github.com/josharian/impl@v1.5.0 github.com/haya14busa/goplay/cmd/goplay@v1.0.0; do \
    n=0; until go install -ldflags='-s -w' $t; do n=$((n+1)); [ $n -lt 4 ] || exit 1; sleep $((n*10)); done; \
    rm -rf /tmp/go /tmp/go-cache; done; rm -rf /root/.config/go

# Coding agents. A newer one that you install yourself lands in /root/.local/bin, which
# comes first and is kept with the workspace.
# Claude Code: Anthropic's package for apk is built for musl, so this is the program
# that its install script would take, with the checksum of the same manifest.
RUN set -e; case $(uname -m) in aarch64) p=linux-arm64 ;; x86_64) p=linux-x64 ;; esac; \
  u=https://downloads.claude.ai/claude-code-releases; v=$(curl -fsSL $u/stable); \
  sum=$(curl -fsSL $u/$v/manifest.json | jq -er ".platforms[\"$p\"].checksum"); \
  curl -fsSLo /usr/local/bin/claude --retry 3 $u/$v/$p/claude; \
  echo "$sum  /usr/local/bin/claude" | sha256sum -c -; chmod 755 /usr/local/bin/claude
# Settings that no one in the workspace overrides: the image brings the updates, and nothing
# of the account comes in or goes out by itself. The workspace is the sandbox, so Claude
# Code's own one is off; it cannot start on this kernel.
COPY --chmod=644 guest/claude/managed-settings.json /etc/claude-code/managed-settings.d/10-go-workspace.json
# pi, the latest release, with its own install script, which checks the download.
# `pi upgrade` runs the same script: guest/zsh/zshenv gives it the same folder.
RUN set -e; curl -fsSLo /tmp/pi.sh --retry 3 https://raw.githubusercontent.com/dimetron/pi-go/main/scripts/install.sh; \
  n=0; until INSTALL_DIR=/usr/local/bin sh /tmp/pi.sh; do n=$((n+1)); [ $n -lt 4 ] || exit 1; sleep $((n*10)); done; \
  rm /tmp/pi.sh

# zsh with Oh My Zsh and Starship
COPY guest/zsh/zshenv guest/zsh/zshrc guest/zsh/light.zsh guest/zsh/highlighting.zsh /etc/zsh/
RUN zsh -fc "autoload -Uz compinit && compinit -u -d /usr/share/zsh/light.zcompdump" && test -s /usr/share/zsh/light.zcompdump
COPY guest/zsh/starship.toml /etc/starship.toml
# for logins over SSH, as in the app
RUN sed -i "/^root:/s#:[^:]*\$#:/bin/zsh#" /etc/passwd && grep -q "^root:.*/bin/zsh" /etc/passwd

COPY guest/profile.sh /etc/profile.d/shell.sh
COPY --chmod=755 guest/addon /usr/local/bin/addon
COPY --chmod=755 guest/tailscale /usr/local/bin/tailscale
COPY --chmod=755 guest/browser /usr/local/bin/browser
COPY --chmod=755 guest/apk-hook /etc/apk/commit_hooks.d/go-workspace
COPY --chmod=755 linux/src/go-workspace-guest /usr/local/bin/go-workspace-guest

# buildah reads the attributes of a link through /proc/self/fd. On a volume, gVisor
# then looks for the target of an absolute link in the machine that builds, and
# buildah skips the link if there is none. Relative ones work.
RUN find / -xdev -type l | while read -r l; do \
      t=$(readlink "$l"); \
      case $t in /proc/* | /dev/* | /sys/* | /run/* | /var/run*) continue ;; /*) ;; *) continue ;; esac; \
      ln -sfn "$(dirname "$l" | sed 's#^/$##; s#/[^/]*#../#g')${t#/}" "$l" || exit 1; done && \
    case $(readlink /usr/bin/tailscale) in /*) exit 1 ;; esac

# Your own tools, for example:
# RUN arkade get --path /usr/local/bin kind yq
