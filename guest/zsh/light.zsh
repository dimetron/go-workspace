# A shell that looks much like the one in zshrc, but starts no program: neither
# when it opens nor for a prompt.

ZSH=/usr/share/oh-my-zsh
autoload -Uz compinit add-zsh-hook
compinit -C -d /usr/share/zsh/light.zcompdump # made with the image
zstyle ':completion:*' menu select
zstyle ':completion:*' matcher-list 'm:{[:lower:][:upper:]}={[:upper:][:lower:]}' 'r:|=*' 'l:|=* r:|=*'
WORDCHARS=
HISTFILE=~/.zsh_history HISTSIZE=50000 SAVEHIST=10000
setopt extended_history hist_ignore_dups hist_ignore_space hist_verify share_history
setopt auto_cd auto_pushd pushd_ignore_dups interactive_comments prompt_subst no_beep
source $ZSH/lib/key-bindings.zsh
alias ls='ls --color=auto' ll='ls -lh --color=auto' la='ls -lAh --color=auto' grep='grep --color=auto'
alias g=git gst='git status' gd='git diff' gco='git checkout' gl='git pull' gp='git push' k=kubectl

source /etc/zsh/highlighting.zsh
source /usr/share/zsh/plugins/zsh-autosuggestions/zsh-autosuggestions.zsh
unset ZSH_AUTOSUGGEST_USE_ASYNC # it would start a process for each key

# The branch, read from the files of git.
_light_branch() {
  local dir=$PWD git head
  branch=
  while [[ ! -e $dir/.git ]]; do
    [[ $dir == / ]] && return
    dir=${dir:h}
  done
  git=$dir/.git
  if [[ -f $git ]]; then # a worktree
    read -r git < $git
    git=${git#gitdir: }
    [[ $git == /* ]] || git=$dir/$git
  fi
  read -r head < $git/HEAD 2>/dev/null || return
  [[ $head == ref:* ]] && branch=" on %F{magenta}${${head#ref: refs/heads/}//\%/%%}%f" || branch=" at %F{magenta}${head[1,7]}%f"
}
_light_title() { print -Pn '\e]0;%~\a\e]7;file://%M'; print -n "${PWD// /%20}\e\\" }
_light_running() { print -rn -- $'\e]0;'"${${(z)1}[1]}"$'\a' }
add-zsh-hook precmd _light_branch
add-zsh-hook precmd _light_title
add-zsh-hook preexec _light_running
PROMPT=$'\n%B%F{red}%n%f%b in %B%F{red}🎃 %m%f %F{cyan}%~%f%b${branch}\n%B%(?.%F{green}.%F{red})❯%f%b '
source /usr/share/zsh/plugins/zsh-syntax-highlighting/zsh-syntax-highlighting.zsh # must be the last
