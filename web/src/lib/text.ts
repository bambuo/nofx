/**
 * 文本工具
 *
 * stripLeadingIcons：移除翻译字符串或标题开头的装饰性 emoji/符号，
 * 使组件可以放置自己的图标，
 * 而不会显示重复图标。
 */

/**
 * 去除开头装饰性 emoji/符号及其后的任意分隔符（空格、冒号、点等）。
 */
export function stripLeadingIcons(input: string | undefined | null): string {
  if (!input) return ''
  let s = String(input)

  // 1) 去除常见 emoji/符号区段（箭头、杂项符号、几何图形、表情等）
  //    覆盖常见范围；比使用 Unicode 属性类兼容性更好。
  s = s.replace(
    /^[\s\u2190-\u21FF\u2300-\u23FF\u2460-\u24FF\u25A0-\u25FF\u2600-\u27BF\u2B00-\u2BFF\u1F000-\u1FAFF]+/u,
    ''
  )

  // 2) 去除可能残留的开头分隔符（空格、连字符、冒号、间隔号等）
  s = s.replace(/^[\s\-:•·]+/, '')

  return s.trim()
}

export default { stripLeadingIcons }
