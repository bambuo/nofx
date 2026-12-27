/**
 * 高风险写操作的双阶段确认封装。
 *
 * 服务端开启 CONFIRMATION_REQUIRED 后，确认型接口首次请求返回
 * 409 confirmation_required 与操作预览；这里弹窗展示预览内容，
 * 用户确认后携带 X-Confirm-Token 重放同一请求。开关关闭时服务器
 * 直接执行，此封装的第一阶段响应即为最终结果，行为不变。
 */

import { ApiError, currentLanguage, type ApiResponse } from '../httpClient'
import { confirmToast } from '../notify'
import { t } from '../../i18n/translations'

/** 用户取消了确认弹窗；调用方应静默返回，不提示失败。 */
export class ConfirmationCancelledError extends Error {
  constructor() {
    super('Confirmation cancelled by user')
    this.name = 'ConfirmationCancelledError'
  }
}

export function isConfirmationCancelled(error: unknown): boolean {
  return error instanceof ConfirmationCancelledError
}

function asApiError(result: ApiResponse<unknown>): ApiError {
  return new ApiError(
    result.message || 'Operation failed',
    result.errorKey,
    result.errorParams,
    result.statusCode
  )
}

/**
 * 执行一个可能需要确认的写操作。
 * op 接收确认令牌（首次为 undefined），返回原始响应。
 * 开启确认时弹窗展示服务器预览；取消时抛出 ConfirmationCancelledError。
 */
export async function confirmRisk<T>(
  op: (confirmToken?: string) => Promise<ApiResponse<T>>
): Promise<T> {
  const lang = currentLanguage()
  const first = await op()
  const needsConfirmation =
    first.statusCode === 409 &&
    first.code === 'confirmation_required' &&
    !!first.confirmation
  if (!needsConfirmation) {
    if (!first.success) throw asApiError(first)
    return first.data as T
  }
  const preview = first.confirmation!
  const ok = await confirmToast(
    `${preview.summary}\n\n${preview.risk_notice}`,
    {
      title: t('serverConfirmation.title', lang),
      okText: t('serverConfirmation.confirm', lang),
      cancelText: t('serverConfirmation.cancel', lang),
    }
  )
  if (!ok) throw new ConfirmationCancelledError()
  const second = await op(preview.id)
  if (!second.success) throw asApiError(second)
  return second.data as T
}

/** 构造携带确认令牌的请求头；无令牌时返回空对象。 */
export function confirmHeaders(confirmToken?: string): Record<string, string> {
  return confirmToken ? { 'X-Confirm-Token': confirmToken } : {}
}
