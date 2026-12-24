#!/usr/bin/env sh
if [ -z "$husky_skip_init" ]; then
  debug () {
    if [ "$HUSKY_DEBUG" = "1" ]; then
      echo "husky（调试）- $1"
    fi
  }

  readonly hook_name="$(basename -- "$0")"
  debug "正在启动 $hook_name..."

  if [ "$HUSKY" = "0" ]; then
    debug "HUSKY 环境变量设为 0，跳过钩子"
    exit 0
  fi

  if [ -f ~/.huskyrc ]; then
    debug "正在加载 ~/.huskyrc"
    . ~/.huskyrc
  fi

  readonly husky_skip_init=1
  export husky_skip_init
  sh -e "$0" "$@"
  exitCode="$?"

  if [ $exitCode != 0 ]; then
    echo "husky - $hook_name 钩子已退出，退出码为 $exitCode（错误）"
  fi

  if [ $exitCode = 127 ]; then
    echo "husky - 在 PATH=$PATH 中找不到命令"
  fi

  exit $exitCode
fi
