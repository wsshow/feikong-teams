# 加载用户原有的交互配置，然后安装本次 PTY 的协作按键。
[[ -r ~/.bashrc ]] && source ~/.bashrc
(( BASH_VERSINFO[0] > 4 || BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] >= 4 )) || return
__fk_mark() { builtin printf '\033]777;fk-__NONCE__:%s\007' "$1"; }
__fk_arm() {
  __fk_armed=
  if [[ -z $READLINE_LINE ]]; then
    __fk_armed=1
    __fk_mark accept
  else
    __fk_mark busy
  fi
}
__fk_run() {
  [[ $__fk_armed == 1 ]] || return
  __fk_armed=
  local line=$READLINE_LINE code
  local -a argv
  READLINE_LINE=
  READLINE_POINT=0
  IFS=' ' builtin read -r -a argv <<< "$line"
  builtin printf '\r%s\r\n' "$line"
  __fk_mark begin
  if [[ $line == 'cd -- '* ]]; then
    if builtin cd -- "${line#cd -- }"; then code=0; else code=$?; fi
  elif builtin command -p "${argv[@]}"; then code=0; else code=$?; fi
  __fk_mark "end-$code"
  builtin history -s "$line"
  __fk_mark ready
}
builtin bind 'set enable-bracketed-paste on'
for __fk_map in emacs-standard vi-insert vi-command; do
  builtin bind -m "$__fk_map" -x '"\e[91;7~":__fk_arm'
  builtin bind -m "$__fk_map" -x '"\e[92;7~":__fk_run'
done
# 提示符重绘可能发生在半行输入中，仅在命令真正结束时重新报告就绪。
if [[ $(builtin declare -p PROMPT_COMMAND 2>/dev/null) == 'declare -a '* ]]; then
  PROMPT_COMMAND+=('__fk_mark ready')
else
  PROMPT_COMMAND="${PROMPT_COMMAND:+$PROMPT_COMMAND$'\n'}__fk_mark ready"
fi
PS0+="\e]777;fk-__NONCE__:running\a"
