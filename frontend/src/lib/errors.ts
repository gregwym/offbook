// describeError reads what the server said about a failed request: its message
// and, when it names one, the code a form uses to mark the right field.
export function describeError(err: unknown): { code: string | null; message: string } {
  const body = (err as { response?: { data?: { error?: string; code?: string } } } | null)?.response?.data
  if (body?.error) return { code: body.code ?? null, message: body.error }
  return { code: null, message: err instanceof Error ? err.message : 'request failed' }
}

export const errMsg = (err: unknown): string => describeError(err).message
