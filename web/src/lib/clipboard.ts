import { notify } from './notify'

/**
 * 复制文本到剪贴板并显示 toast 通知。
 */
export async function copyWithToast(text: string, successMsg = 'Copied') {
  try {
    if (navigator?.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
    } else {
      // 回退：创建临时 textarea 进行复制
      const el = document.createElement('textarea')
      el.value = text
      el.style.position = 'fixed'
      el.style.left = '-9999px'
      document.body.appendChild(el)
      el.select()
      document.execCommand('copy')
      document.body.removeChild(el)
    }
    notify.success(successMsg)
    return true
  } catch (err) {
    console.error('Clipboard copy failed:', err)
    notify.error('Copy failed')
    return false
  }
}

export default { copyWithToast }
