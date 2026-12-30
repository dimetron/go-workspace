# The Linux image of every workspace. Add your own tools at the end, then run
# `task app`, or `task build` for the command line only.
#
# Packages of Alpine belong in apk.list; anything else goes here. The build runs
# in a guest of our own (`task image`), and Docker is not needed for it.
FROM scratch
ARG ALPINE
# aarch64, or x86_64 for servers with an Intel or AMD processor
ARG ARCH=aarch64
ADD linux/src/alpine-minirootfs-${ALPINE}-${ARCH}.tar.gz /
# /root/.local/bin first: tools that install for the user (pip --user, pipx, uv, curl | sh installers) land there.
# /root/go/bin last: what `go install` builds.
# Other users get their own folders from /etc/profile.d/shell.sh and /etc/zsh/zshenv.
ENV PATH=/root/.local/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:/root/go/bin

COPY apk.list /tmp/
# The root filesystem is older than the packages, so its own ones get their fixes too.
RUN apk upgrade --no-cache && apk add --no-cache $(sed 's/#.*//' /tmp/apk.list) && rm /tmp/apk.list
# The nftables variants of these commands know fewer matches of this kernel.
RUN mkdir -p /usr/local/sbin && for t in iptables ip6tables; do for s in "" -save -restore; do \
      ln -s /usr/sbin/$t-legacy$s /usr/local/sbin/$t$s; done; done

# arkade installs command line tools and Kubernetes apps: arkade get --help
RUN case $(uname -m) in \
    aarch64) f=arkade-arm64 sum=4e4c9f38155265a88a67b29e740ec12bad97cfe1d9ce122f379f5d7c2622162f ;; \
    x86_64) f=arkade sum=6f90d0e822a17b0849c913ab1d5aacd1e11775d472ddadc9d1974796aea834ee ;; esac && \
  curl -fsSLo /usr/local/bin/arkade https://github.com/alexellis/arkade/releases/download/0.12.3/$f && \
  echo "$sum  /usr/local/bin/arkade" | sha256sum -c - && chmod 755 /usr/local/bin/arkade
RUN arkade completion zsh > /usr/share/zsh/site-functions/_arkade

# oc, the command line of OpenShift: https://mirror.openshift.com/pub/openshift-v4/aarch64/clients/ocp/
# It is built for glibc and runs with gcompat. The archive's kubectl is the same program again.
RUN case $(uname -m) in \
    aarch64) a=arm64 sum=4f74c3fcc087c4d02d0cd1d4418c4372456d3d6d292912f9b282b2f0a6999d25 ;; \
    x86_64) a=amd64 sum=41d19c524247a48e845b7f87a298fdaf106c9cb6475083b5e96ebb627417fe54 ;; esac && \
  curl -fsSLo /tmp/oc.tar.gz https://mirror.openshift.com/pub/openshift-v4/$(uname -m)/clients/ocp/5.0.6/openshift-client-linux-$a-rhel9-5.0.6.tar.gz && \
  echo "$sum  /tmp/oc.tar.gz" | sha256sum -c - && \
  tar -xzf /tmp/oc.tar.gz -C /usr/local/bin oc && chown root:root /usr/local/bin/oc && rm /tmp/oc.tar.gz && \
  oc completion zsh > /usr/share/zsh/site-functions/_oc

# Coding agents. A newer one that you install yourself lands in /root/.local/bin, which
# comes first and is kept with the workspace.
# Claude Code, from Anthropic's signed repository: https://code.claude.com/docs/en/setup
ADD --checksum=sha256:395759c1f7449ef4cdef305a42e820f3c766d6090d142634ebdb049f113168b6 --chmod=644 \
  https://downloads.claude.ai/keys/claude-code.rsa.pub /etc/apk/keys/
RUN echo https://downloads.claude.ai/claude-code/apk/stable >> /etc/apk/repositories && apk add --no-cache claude-code
# pi: https://github.com/dimetron/pi-go/releases
RUN case $(uname -m) in \
    aarch64) a=arm64 sum=b295db7a85d6592cdc3eef0245338f228cff925fbdae1b0b15b488e88a41a4c5 ;; \
    x86_64) a=amd64 sum=ecc5ae37463d27834b7e4a8b02fcf8c2abd880719eb73847272ba929fad7e833 ;; esac && \
  curl -fsSLo /tmp/pi.tar.gz https://github.com/dimetron/pi-go/releases/download/v0.6.0/pi-go_0.6.0_linux_$a.tar.gz && \
  echo "$sum  /tmp/pi.tar.gz" | sha256sum -c - && \
  tar -xzf /tmp/pi.tar.gz -C /usr/local/bin pi && chown root:root /usr/local/bin/pi && rm /tmp/pi.tar.gz

# zsh with Oh My Zsh and Starship
COPY guest/zsh/zshenv guest/zsh/zshrc guest/zsh/light.zsh guest/zsh/highlighting.zsh /etc/zsh/
RUN zsh -fc "autoload -Uz compinit && compinit -u -d /usr/share/zsh/light.zcompdump" && test -s /usr/share/zsh/light.zcompdump
COPY guest/zsh/starship.toml /etc/starship.toml
# for logins over SSH, as in the app
RUN sed -i "/^root:/s#/bin/sh\$#/bin/zsh#" /etc/passwd && grep -q "^root:.*/bin/zsh" /etc/passwd

COPY guest/profile.sh /etc/profile.d/shell.sh
COPY --chmod=755 guest/addon /usr/local/bin/addon
COPY --chmod=755 guest/tailscale /usr/local/bin/tailscale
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
