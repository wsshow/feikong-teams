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
__fk_echo_line() {
  # bind -x 已擦除可编辑行；多行提示符的前几行仍在屏幕上。
  local __fk_prompt=${PS1@P}
  __fk_prompt=${__fk_prompt##*$'\n'}
  __fk_prompt=${__fk_prompt//$'\001'/}
  __fk_prompt=${__fk_prompt//$'\002'/}
  builtin printf '%s%s\n' "$__fk_prompt" "$1"
}
__fk_run() {
  [[ $__fk_armed == 1 ]] || return
  __fk_armed=
  local line=$READLINE_LINE code
  READLINE_LINE=
  READLINE_POINT=0
  __fk_echo_line "$line"
  __fk_mark begin
  if builtin eval -- "$line"; then code=0; else code=$?; fi
  __fk_mark "end-$code"
  builtin history -s "$line"
  __fk_mark ready
  # 输出占用了新行，请 Readline 完整重绘下一处提示符。
  return 124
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
