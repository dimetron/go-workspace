# For login shells in a workspace.
# ~/.local/bin of whoever logs in, once and in front (root has it from the image already).
case ":$PATH:" in *":$HOME/.local/bin:"*) ;; *) export PATH="$HOME/.local/bin:$PATH" ;; esac
# ~/go/bin (go install) at the end.
case ":$PATH:" in *":$HOME/go/bin:"*) ;; *) export PATH="$PATH:$HOME/go/bin" ;; esac
# The Go tools of the image come after your own.
case ":$PATH:" in *":/usr/local/lib/go-tools/bin:"*) ;; *) export PATH="$PATH:/usr/local/lib/go-tools/bin" ;; esac
alias ll='ls -lah'
alias k=kubectl
[ -S /run/ssh-agent.sock ] && export SSH_AUTH_SOCK=/run/ssh-agent.sock
