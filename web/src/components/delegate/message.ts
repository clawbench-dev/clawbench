export function delegateLabel(text: unknown) {
  const value = String(text ?? '')
  if (value.startsWith('以下是平台转来的成员审批请求')) return 'delegate.approvalSource'
  if (value.startsWith('委派已继续')) return 'delegate.resumed'
  return 'delegate.resultSource'
}
